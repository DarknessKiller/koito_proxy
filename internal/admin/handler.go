package admin

import (
	"database/sql"
	"koito_proxy/internal/model"
	"koito_proxy/internal/response"
	"koito_proxy/internal/rules"
	"koito_proxy/internal/service"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

type Handler struct {
	ruleService *service.RuleService
}

func NewHandler(ruleService *service.RuleService) *Handler {
	return &Handler{ruleService: ruleService}
}

type RuleRequest struct {
	MatchTrackName      *string  `json:"match_track_name,omitempty"`
	MatchArtistName     *string  `json:"match_artist_name,omitempty"`
	MatchReleaseName    *string  `json:"match_release_name,omitempty"`
	MatchArtistNames    []string `json:"match_artist_names,omitempty"`
	MatchDurationBucket *int32   `json:"match_duration_bucket,omitempty"`
	MatchMBID           *string  `json:"match_mbid,omitempty"`
	ReplaceTrackName    *string  `json:"replace_track_name,omitempty"`
	ReplaceArtistName   *string  `json:"replace_artist_name,omitempty"`
	ReplaceReleaseName  *string  `json:"replace_release_name,omitempty"`
	ReplaceArtistNames  []string `json:"replace_artist_names,omitempty"`
	Enabled             *bool    `json:"enabled,omitempty"`
}

type RuleResponse struct {
	ID                  string   `json:"id"`
	MatchTrackName      *string  `json:"match_track_name,omitempty"`
	MatchArtistName     *string  `json:"match_artist_name,omitempty"`
	MatchReleaseName    *string  `json:"match_release_name,omitempty"`
	MatchArtistNames    []string `json:"match_artist_names,omitempty"`
	MatchDurationBucket *int32   `json:"match_duration_bucket,omitempty"`
	MatchMBID           *string  `json:"match_mbid,omitempty"`
	ReplaceTrackName    *string  `json:"replace_track_name,omitempty"`
	ReplaceArtistName   *string  `json:"replace_artist_name,omitempty"`
	ReplaceReleaseName  *string  `json:"replace_release_name,omitempty"`
	ReplaceArtistNames  []string `json:"replace_artist_names,omitempty"`
	Enabled             bool     `json:"enabled"`
	Priority            int      `json:"priority"`
	Valid               bool     `json:"valid"`
	CreatedAt           string   `json:"created_at"`
	UpdatedAt           string   `json:"updated_at"`
}

func (h *Handler) CheckAuth(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *Handler) ListRules(c *gin.Context) {
	rules, err := h.ruleService.List(c.Request.Context())
	if err != nil {
		slog.Error("failed to list rules", "error", err)
		response.RespondInternalError(c)
		return
	}

	resp := make([]RuleResponse, 0, len(rules))
	for _, r := range rules {
		resp = append(resp, ruleToResponse(r))
	}

	c.JSON(http.StatusOK, resp)
}

func (h *Handler) GetRule(c *gin.Context) {
	id := c.Param("id")
	rule, err := h.ruleService.GetByID(c.Request.Context(), id)
	if err != nil {
		slog.Error("failed to get rule", "id", id, "error", err)
		c.JSON(http.StatusNotFound, gin.H{"error": "rule not found"})
		return
	}

	c.JSON(http.StatusOK, ruleToResponse(*rule))
}

func (h *Handler) CreateRule(c *gin.Context) {
	var req RuleRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		slog.Error("failed to bind create rule request", "error", err)
		response.RespondBadRequest(c, response.ErrInvalidRequest)
		return
	}

	if msg := validateMatchReplace(req); msg != "" {
		slog.Error("rule validation failed", "error", msg)
		response.RespondBadRequest(c, msg)
		return
	}

	rule := requestToRule(req)

	if err := h.ruleService.Create(c.Request.Context(), rule); err != nil {
		slog.Error("failed to create rule", "error", err)
		response.RespondInternalError(c)
		return
	}

	slog.Info("rule created", "id", rule.ID.String())
	c.JSON(http.StatusCreated, ruleToResponse(*rule))
}

func (h *Handler) UpdateRule(c *gin.Context) {
	id := c.Param("id")

	existing, err := h.ruleService.GetByID(c.Request.Context(), id)
	if err != nil {
		slog.Error("failed to get rule for update", "id", id, "error", err)
		c.JSON(http.StatusNotFound, gin.H{"error": "rule not found"})
		return
	}

	var req RuleRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		slog.Error("failed to bind update rule request", "error", err)
		response.RespondBadRequest(c, response.ErrInvalidRequest)
		return
	}

	if msg := validateMatchReplace(req); msg != "" {
		slog.Error("rule validation failed", "error", msg)
		response.RespondBadRequest(c, msg)
		return
	}

	updated := applyRequestToRule(existing, &req)

	if err := h.ruleService.Update(c.Request.Context(), id, updated); err != nil {
		slog.Error("failed to update rule", "id", id, "error", err)
		response.RespondInternalError(c)
		return
	}

	slog.Info("rule updated", "id", id)
	c.JSON(http.StatusOK, ruleToResponse(*updated))
}

func (h *Handler) DeleteRule(c *gin.Context) {
	id := c.Param("id")

	if err := h.ruleService.Delete(c.Request.Context(), id); err != nil {
		slog.Error("failed to delete rule", "id", id, "error", err)
		c.JSON(http.StatusNotFound, gin.H{"error": "rule not found"})
		return
	}

	slog.Info("rule deleted", "id", id)
	c.Status(http.StatusNoContent)
}

func ruleToResponse(r model.Rule) RuleResponse {
	resp := RuleResponse{
		ID:                 r.ID.String(),
		MatchArtistNames:   r.MatchArtistNames,
		ReplaceArtistNames: r.ReplaceArtistNames,
		Enabled:            r.Enabled != nil && *r.Enabled,
		CreatedAt:          r.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
		UpdatedAt:          r.UpdatedAt.Format("2006-01-02T15:04:05Z07:00"),
	}

	if r.MatchDurationBucket != 0 {
		v := r.MatchDurationBucket
		resp.MatchDurationBucket = &v
	}
	if r.MatchTrackName.Valid {
		resp.MatchTrackName = &r.MatchTrackName.String
	}
	if r.MatchArtistName.Valid {
		resp.MatchArtistName = &r.MatchArtistName.String
	}
	if r.MatchReleaseName.Valid {
		resp.MatchReleaseName = &r.MatchReleaseName.String
	}
	if r.MatchMBID.Valid {
		resp.MatchMBID = &r.MatchMBID.String
	}
	if r.ReplaceTrackName.Valid {
		resp.ReplaceTrackName = &r.ReplaceTrackName.String
	}
	if r.ReplaceArtistName.Valid {
		resp.ReplaceArtistName = &r.ReplaceArtistName.String
	}
	if r.ReplaceReleaseName.Valid {
		resp.ReplaceReleaseName = &r.ReplaceReleaseName.String
	}

	compiled := rules.CompileRule(r)
	resp.Priority = compiled.Priority
	resp.Valid = compiled.Valid

	return resp
}

func requestToRule(req RuleRequest) *model.Rule {
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	return &model.Rule{
		MatchTrackName:      nullStr(req.MatchTrackName),
		MatchArtistName:     nullStr(req.MatchArtistName),
		MatchReleaseName:    nullStr(req.MatchReleaseName),
		MatchArtistNames:    req.MatchArtistNames,
		MatchDurationBucket: int32Val(req.MatchDurationBucket),
		MatchMBID:           nullStr(req.MatchMBID),
		ReplaceTrackName:    nullStr(req.ReplaceTrackName),
		ReplaceArtistName:   nullStr(req.ReplaceArtistName),
		ReplaceReleaseName:  nullStr(req.ReplaceReleaseName),
		ReplaceArtistNames:  req.ReplaceArtistNames,
		Enabled:             &enabled,
	}
}

func applyRequestToRule(existing *model.Rule, req *RuleRequest) *model.Rule {
	if req.MatchTrackName != nil {
		existing.MatchTrackName = nullStr(req.MatchTrackName)
	}
	if req.MatchArtistName != nil {
		existing.MatchArtistName = nullStr(req.MatchArtistName)
	}
	if req.MatchReleaseName != nil {
		existing.MatchReleaseName = nullStr(req.MatchReleaseName)
	}
	if req.MatchArtistNames != nil {
		existing.MatchArtistNames = req.MatchArtistNames
	}
	if req.MatchDurationBucket != nil {
		existing.MatchDurationBucket = int32Val(req.MatchDurationBucket)
	}
	if req.MatchMBID != nil {
		existing.MatchMBID = nullStr(req.MatchMBID)
	}
	if req.ReplaceTrackName != nil {
		existing.ReplaceTrackName = nullStr(req.ReplaceTrackName)
	}
	if req.ReplaceArtistName != nil {
		existing.ReplaceArtistName = nullStr(req.ReplaceArtistName)
	}
	if req.ReplaceReleaseName != nil {
		existing.ReplaceReleaseName = nullStr(req.ReplaceReleaseName)
	}
	if req.ReplaceArtistNames != nil {
		existing.ReplaceArtistNames = req.ReplaceArtistNames
	}
	if req.Enabled != nil {
		existing.Enabled = req.Enabled
	}
	return existing
}

func nullStr(s *string) sql.NullString {
	if s == nil {
		return sql.NullString{Valid: false}
	}
	trimmed := strings.TrimSpace(*s)
	return sql.NullString{String: trimmed, Valid: trimmed != ""}
}

func int32Val(p *int32) int32 {
	if p == nil {
		return 0
	}
	return *p
}

func validateMatchReplace(req RuleRequest) string {
	matchCount := 0
	if req.MatchTrackName != nil {
		matchCount++
	}
	if req.MatchArtistName != nil {
		matchCount++
	}
	if req.MatchReleaseName != nil {
		matchCount++
	}
	if len(req.MatchArtistNames) > 0 {
		matchCount++
	}
	if req.MatchDurationBucket != nil {
		matchCount++
	}
	if req.MatchMBID != nil {
		matchCount++
	}

	replaceCount := 0
	if req.ReplaceTrackName != nil {
		replaceCount++
	}
	if req.ReplaceArtistName != nil {
		replaceCount++
	}
	if req.ReplaceReleaseName != nil {
		replaceCount++
	}
	if len(req.ReplaceArtistNames) > 0 {
		replaceCount++
	}

	if matchCount == 0 && replaceCount == 0 {
		return response.ErrNoFields
	}

	if replaceCount == 0 {
		return ""
	}

	if (req.MatchTrackName != nil || req.MatchReleaseName != nil) && matchCount < 2 {
		return response.ErrAtLeastTwoMatchFields
	}

	if matchCount == 0 {
		return response.ErrAtLeastOneMatchField
	}

	return ""
}
