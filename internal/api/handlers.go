package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/namelens/namelens/internal/core"
	"github.com/namelens/namelens/internal/core/engine"
)

// APIError represents a structured error from control plane operations.
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	return e.Message
}

// Server implements the ServerInterface for the control plane API.
type Server struct {
	orchestrator      *engine.Orchestrator
	version           string
	inferenceDisabled func() bool
}

// Ensure Server implements ServerInterface at compile time.
var _ ServerInterface = (*Server)(nil)

// NewServer creates a new API server.
func NewServer(orchestrator *engine.Orchestrator, version string) *Server {
	return &Server{
		orchestrator: orchestrator,
		version:      version,
	}
}

// SetInferenceDisabledFunc configures a live circuit-breaker predicate checked
// whenever a caller requests AI inference (expert=true).
func (s *Server) SetInferenceDisabledFunc(fn func() bool) {
	s.inferenceDisabled = fn
}

// IsInferenceDisabled reports whether AI inference is currently disabled.
func (s *Server) IsInferenceDisabled() bool {
	return s.inferenceDisabled != nil && s.inferenceDisabled()
}

// Version returns the server version string.
func (s *Server) Version() string {
	return s.version
}

// GetHealth returns the server health status.
// (GET /health)
func (s *Server) GetHealth(w http.ResponseWriter, r *http.Request) {
	// Simple health check - if we're responding, we're healthy
	// The existing /health endpoint in the server package handles detailed checks
	writeJSON(w, http.StatusOK, HealthResponse{
		Status:  Healthy,
		Version: &s.version,
	})
}

// StatusData returns the current provider availability snapshot.
func (s *Server) StatusData() StatusResponse {
	providers := make(map[string]ProviderStatus)

	// Report provider availability based on configured checkers
	if s.orchestrator != nil {
		for checkType := range s.orchestrator.Checkers {
			providers[string(checkType)] = ProviderStatus{
				Available: true,
			}
		}
		for name := range s.orchestrator.RegistryCheckers {
			providers[name] = ProviderStatus{
				Available: true,
			}
		}
		for name := range s.orchestrator.HandleCheckers {
			providers[name] = ProviderStatus{
				Available: true,
			}
		}
	}

	return StatusResponse{
		Providers: providers,
	}
}

// GetStatus returns server status including rate limits.
// (GET /v1/status)
func (s *Server) GetStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.StatusData())
}

// CheckNameData executes a name availability check and returns the structured response.
func (s *Server) CheckNameData(ctx context.Context, req CheckRequest) (CheckResponse, error) {
	// Validate name
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return CheckResponse{}, &APIError{Status: http.StatusBadRequest, Code: "bad_request", Message: "name is required"}
	}
	if len(name) > 63 {
		return CheckResponse{}, &APIError{Status: http.StatusBadRequest, Code: "bad_request", Message: "name exceeds maximum length of 63 characters"}
	}
	if req.Expert != nil && *req.Expert && s.IsInferenceDisabled() {
		return CheckResponse{}, &APIError{Status: http.StatusServiceUnavailable, Code: "inference_disabled", Message: "AI inference is currently disabled by server circuit breaker"}
	}

	// Build profile from request
	profile, err := s.buildProfile(req.Profile, req.Tlds, req.Registries, req.Handles)
	if err != nil {
		return CheckResponse{}, &APIError{Status: http.StatusBadRequest, Code: "bad_request", Message: err.Error()}
	}

	if s.orchestrator == nil {
		return CheckResponse{}, &APIError{Status: http.StatusInternalServerError, Code: "internal_error", Message: "orchestrator not initialized"}
	}

	// Run checks
	results, err := s.orchestrator.Check(ctx, name, profile)
	if err != nil {
		return CheckResponse{}, &APIError{Status: http.StatusInternalServerError, Code: "internal_error", Message: err.Error()}
	}

	// Convert results
	apiResults := make([]CheckResult, 0, len(results))
	for _, result := range results {
		apiResults = append(apiResults, toAPICheckResult(result))
	}

	// Calculate summary
	summary := calculateSummary(results)

	response := CheckResponse{
		Name:    name,
		Results: apiResults,
		Summary: summary,
	}

	// TODO: Add expert analysis if req.Expert is true

	return response, nil
}

// CheckName performs a name availability check.
// (POST /v1/check)
func (s *Server) CheckName(w http.ResponseWriter, r *http.Request) {
	var req CheckRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErrorJSON(w, http.StatusBadRequest, "bad_request", "invalid JSON: "+err.Error())
		return
	}

	response, err := s.CheckNameData(r.Context(), req)
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			writeErrorJSON(w, apiErr.Status, apiErr.Code, apiErr.Message)
			return
		}
		writeErrorJSON(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}

	writeJSON(w, http.StatusOK, response)
}

// CompareCandidatesData compares multiple name candidates and returns the structured response.
func (s *Server) CompareCandidatesData(ctx context.Context, req CompareRequest) (CompareResponse, error) {
	// Validate names
	if len(req.Names) < 2 {
		return CompareResponse{}, &APIError{Status: http.StatusBadRequest, Code: "bad_request", Message: "at least 2 names required for comparison"}
	}
	if len(req.Names) > 10 {
		return CompareResponse{}, &APIError{Status: http.StatusBadRequest, Code: "bad_request", Message: "maximum 10 names for comparison"}
	}
	if req.Expert != nil && *req.Expert && s.IsInferenceDisabled() {
		return CompareResponse{}, &APIError{Status: http.StatusServiceUnavailable, Code: "inference_disabled", Message: "AI inference is currently disabled by server circuit breaker"}
	}

	// Build profile
	profile, err := s.buildCompareProfile(req.Profile, req.Tlds, req.Registries, req.Handles)
	if err != nil {
		return CompareResponse{}, &APIError{Status: http.StatusBadRequest, Code: "bad_request", Message: err.Error()}
	}

	if s.orchestrator == nil {
		return CompareResponse{}, &APIError{Status: http.StatusInternalServerError, Code: "internal_error", Message: "orchestrator not initialized"}
	}

	candidates := make([]CompareCandidate, 0, len(req.Names))

	for _, name := range req.Names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}

		results, err := s.orchestrator.Check(ctx, name, profile)
		if err != nil {
			// Include error in results
			candidates = append(candidates, CompareCandidate{
				Name:    name,
				Results: []CheckResult{},
				Summary: CheckSummary{Total: 0},
			})
			continue
		}

		apiResults := make([]CheckResult, 0, len(results))
		for _, result := range results {
			apiResults = append(apiResults, toAPICheckResult(result))
		}

		candidates = append(candidates, CompareCandidate{
			Name:    name,
			Results: apiResults,
			Summary: calculateSummary(results),
		})
	}

	return CompareResponse{
		Candidates: candidates,
	}, nil
}

// CompareCandidates compares multiple name candidates.
// (POST /v1/compare)
func (s *Server) CompareCandidates(w http.ResponseWriter, r *http.Request) {
	var req CompareRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErrorJSON(w, http.StatusBadRequest, "bad_request", "invalid JSON: "+err.Error())
		return
	}

	response, err := s.CompareCandidatesData(r.Context(), req)
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			writeErrorJSON(w, apiErr.Status, apiErr.Code, apiErr.Message)
			return
		}
		writeErrorJSON(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}

	writeJSON(w, http.StatusOK, response)
}

// ListProfilesData returns all built-in check profiles.
func (s *Server) ListProfilesData() ProfileListResponse {
	profiles := make([]Profile, 0, len(core.BuiltInProfiles))

	for _, p := range core.BuiltInProfiles {
		isBuiltin := true
		profiles = append(profiles, Profile{
			Name:        p.Name,
			Description: &p.Description,
			Tlds:        &p.TLDs,
			Registries:  &p.Registries,
			Handles:     &p.Handles,
			IsBuiltin:   &isBuiltin,
		})
	}

	return ProfileListResponse{
		Profiles: profiles,
	}
}

// ListProfiles returns all available check profiles.
// (GET /v1/profiles)
func (s *Server) ListProfiles(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.ListProfilesData())
}

// buildProfile constructs a core.Profile from API request parameters.
// Returns an error if an invalid profile name is specified.
func (s *Server) buildProfile(
	profileName *CheckRequestProfile,
	tlds *[]string,
	registries *[]CheckRequestRegistries,
	handles *[]CheckRequestHandles,
) (core.Profile, error) {
	// Start with a named profile if specified
	var profile core.Profile
	if profileName != nil {
		p, ok := core.FindBuiltInProfile(string(*profileName))
		if !ok {
			return core.Profile{}, fmt.Errorf("invalid profile: %s", string(*profileName))
		}
		profile = *p
	}

	// Override with custom values if provided
	if tlds != nil {
		profile.TLDs = *tlds
	}
	if registries != nil {
		regs := make([]string, len(*registries))
		for i, r := range *registries {
			regs[i] = string(r)
		}
		profile.Registries = regs
	}
	if handles != nil {
		hdls := make([]string, len(*handles))
		for i, h := range *handles {
			hdls[i] = string(h)
		}
		profile.Handles = hdls
	}

	// Default to minimal profile if nothing specified
	if len(profile.TLDs) == 0 && len(profile.Registries) == 0 && len(profile.Handles) == 0 {
		if p, ok := core.FindBuiltInProfile("minimal"); ok {
			profile = *p
		}
	}

	return profile, nil
}

// buildCompareProfile is like buildProfile but for CompareRequest types.
// Returns an error if an invalid profile name is specified.
func (s *Server) buildCompareProfile(
	profileName *CompareRequestProfile,
	tlds *[]string,
	registries *[]CompareRequestRegistries,
	handles *[]CompareRequestHandles,
) (core.Profile, error) {
	var profile core.Profile
	if profileName != nil {
		p, ok := core.FindBuiltInProfile(string(*profileName))
		if !ok {
			return core.Profile{}, fmt.Errorf("invalid profile: %s", string(*profileName))
		}
		profile = *p
	}

	if tlds != nil {
		profile.TLDs = *tlds
	}
	if registries != nil {
		regs := make([]string, len(*registries))
		for i, r := range *registries {
			regs[i] = string(r)
		}
		profile.Registries = regs
	}
	if handles != nil {
		hdls := make([]string, len(*handles))
		for i, h := range *handles {
			hdls[i] = string(h)
		}
		profile.Handles = hdls
	}

	if len(profile.TLDs) == 0 && len(profile.Registries) == 0 && len(profile.Handles) == 0 {
		if p, ok := core.FindBuiltInProfile("minimal"); ok {
			profile = *p
		}
	}

	return profile, nil
}

// toAPICheckResult converts a core.CheckResult to an API CheckResult.
func toAPICheckResult(result *core.CheckResult) CheckResult {
	if result == nil {
		return CheckResult{}
	}

	available := availabilityToString(result.Available)
	checkType := CheckResultCheckType(result.CheckType)

	apiResult := CheckResult{
		Name:      result.Name,
		CheckType: checkType,
		Available: available,
	}

	if result.TLD != "" {
		apiResult.Tld = &result.TLD
	}
	if result.Message != "" {
		apiResult.Message = &result.Message
	}

	// Convert provenance
	prov := Provenance{
		RequestedAt: &result.Provenance.RequestedAt,
		ResolvedAt:  &result.Provenance.ResolvedAt,
		FromCache:   &result.Provenance.FromCache,
	}
	if result.Provenance.Source != "" {
		prov.Source = &result.Provenance.Source
	}
	if result.Provenance.Server != "" {
		prov.Server = &result.Provenance.Server
	}
	if result.Provenance.CacheExpiresAt != nil {
		prov.CacheExpiresAt = result.Provenance.CacheExpiresAt
	}
	apiResult.Provenance = &prov

	return apiResult
}

// availabilityToString converts core.Availability to API string.
func availabilityToString(a core.Availability) CheckResultAvailable {
	switch a {
	case core.AvailabilityAvailable:
		return CheckResultAvailableAvailable
	case core.AvailabilityTaken:
		return CheckResultAvailableTaken
	case core.AvailabilityError:
		return CheckResultAvailableError
	case core.AvailabilityRateLimited:
		return CheckResultAvailableRateLimited
	case core.AvailabilityUnsupported:
		return CheckResultAvailableUnsupported
	default:
		return CheckResultAvailableUnknown
	}
}

// calculateSummary computes a CheckSummary from check results.
func calculateSummary(results []*core.CheckResult) CheckSummary {
	summary := CheckSummary{
		Total: len(results),
	}

	for _, r := range results {
		if r == nil {
			summary.Unknown++
			continue
		}
		switch r.Available {
		case core.AvailabilityAvailable:
			summary.Available++
		case core.AvailabilityTaken:
			summary.Taken++
		default:
			summary.Unknown++
		}
	}

	// Determine risk level
	riskLevel := deriveRiskLevel(results)
	summary.RiskLevel = &riskLevel

	return summary
}

// deriveRiskLevel determines risk based on check results.
func deriveRiskLevel(results []*core.CheckResult) CheckSummaryRiskLevel {
	if len(results) == 0 {
		return CheckSummaryRiskLevelLow
	}

	// High risk if .com is taken
	for _, r := range results {
		if r == nil {
			continue
		}
		if r.CheckType == core.CheckTypeDomain && strings.HasSuffix(r.Name, ".com") {
			if r.Available == core.AvailabilityTaken {
				return CheckSummaryRiskLevelHigh
			}
		}
	}

	// Medium risk if any asset is taken
	for _, r := range results {
		if r == nil {
			continue
		}
		if r.Available == core.AvailabilityTaken {
			return CheckSummaryRiskLevelMedium
		}
	}

	return CheckSummaryRiskLevelLow
}

// writeJSON writes a JSON response.
func writeJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

// writeErrorJSON writes a JSON error response.
func writeErrorJSON(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, ErrorResponse{
		Error: Error{
			Code:    code,
			Message: message,
		},
	})
}
