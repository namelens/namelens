package cmd

import (
	"testing"

	"github.com/namelens/namelens/internal/core"
)

func TestValidateName(t *testing.T) {
	cases := []struct {
		name    string
		wantErr bool
	}{
		{"goodname", false},
		{"good-name", false},
		{"-bad", true},
		{"bad-", true},
		{"bad name", true},
		{"BAD", true},
		{"", true},
	}

	for _, tc := range cases {
		err := validateName(tc.name)
		if tc.wantErr && err == nil {
			t.Fatalf("expected error for %q", tc.name)
		}
		if !tc.wantErr && err != nil {
			t.Fatalf("unexpected error for %q: %v", tc.name, err)
		}
	}
}

func TestNormalizeTLDs(t *testing.T) {
	input := []string{".com", " io ", "com", "dev,app"}
	result := normalizeTLDs(input)
	if len(result) != 4 {
		t.Fatalf("expected 4 tlds, got %d", len(result))
	}
}

func TestSummarizeResultsPrefersInferredNameWhenInputMismatchesChecks(t *testing.T) {
	results := []*core.CheckResult{
		{
			CheckType: core.CheckTypeDomain,
			Name:      "idpbolt.com",
			TLD:       "com",
			Available: core.AvailabilityTaken,
		},
		{
			CheckType: core.CheckTypeNPM,
			Name:      "idpbolt",
			Available: core.AvailabilityAvailable,
		},
	}

	batch := summarizeResults("ailink", results, nil, nil, nil, nil, nil, nil)
	if batch.Name != "idpbolt" {
		t.Fatalf("expected inferred batch name idpbolt, got %q", batch.Name)
	}
}

func TestSummarizeResultsKeepsInputNameWhenChecksMatch(t *testing.T) {
	results := []*core.CheckResult{
		{
			CheckType: core.CheckTypeDomain,
			Name:      "ailink.com",
			TLD:       "com",
			Available: core.AvailabilityTaken,
		},
	}

	batch := summarizeResults("ailink", results, nil, nil, nil, nil, nil, nil)
	if batch.Name != "ailink" {
		t.Fatalf("expected batch name ailink, got %q", batch.Name)
	}
}

func TestApplyProfileTargetOverrides(t *testing.T) {
	base := core.Profile{
		Name:       "oss",
		TLDs:       nil,
		Registries: []string{"cargo", "npm", "pypi"},
		Handles:    []string{"github"},
	}

	// No explicit flags: profile targets preserved.
	unchanged := applyProfileTargetOverrides(base, []string{"com"}, []string{"npm"}, []string{"github"}, false, false, false)
	if len(unchanged.TLDs) != 0 || len(unchanged.Registries) != 3 || len(unchanged.Handles) != 1 {
		t.Fatalf("expected profile unchanged when flags not changed, got %+v", unchanged)
	}

	// Explicit --tlds overrides profile TLDs while keeping registries and handles.
	withTLDs := applyProfileTargetOverrides(base, []string{"com,dev,io"}, nil, nil, true, false, false)
	if len(withTLDs.TLDs) != 3 || withTLDs.TLDs[0] != "com" || withTLDs.TLDs[1] != "dev" || withTLDs.TLDs[2] != "io" {
		t.Fatalf("expected overridden TLDs [com dev io], got %+v", withTLDs.TLDs)
	}
	if len(withTLDs.Registries) != 3 || len(withTLDs.Handles) != 1 {
		t.Fatalf("expected profile registries and handles preserved, got %+v", withTLDs)
	}

	// Explicit empty --registries clears profile registries.
	cleared := applyProfileTargetOverrides(base, nil, []string{""}, nil, false, true, false)
	if len(cleared.Registries) != 0 {
		t.Fatalf("expected registries cleared, got %+v", cleared.Registries)
	}
}
