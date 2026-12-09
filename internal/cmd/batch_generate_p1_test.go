package cmd

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResolveBatchFile(t *testing.T) {
	got, err := resolveBatchFile([]string{"names.txt"}, "")
	require.NoError(t, err)
	require.Equal(t, "names.txt", got)

	got, err = resolveBatchFile(nil, "names.txt")
	require.NoError(t, err)
	require.Equal(t, "names.txt", got)

	// Preserve leading/trailing whitespace in supplied paths.
	got, err = resolveBatchFile([]string{" spaced names.txt "}, "")
	require.NoError(t, err)
	require.Equal(t, " spaced names.txt ", got)

	got, err = resolveBatchFile(nil, " spaced names.txt ")
	require.NoError(t, err)
	require.Equal(t, " spaced names.txt ", got)

	_, err = resolveBatchFile([]string{"a.txt"}, "b.txt")
	require.Error(t, err)

	_, err = resolveBatchFile(nil, "")
	require.Error(t, err)

	_, err = resolveBatchFile([]string{"   "}, "   ")
	require.Error(t, err)
}

func TestBatchCmdHasNoCacheAndFileFlags(t *testing.T) {
	require.NotNil(t, batchCmd.Flags().Lookup("no-cache"))
	require.NotNil(t, batchCmd.Flags().Lookup("file"))
	require.NotNil(t, batchCmd.Flags().ShorthandLookup("f"))
}

func TestSanitizeGenerateCandidates(t *testing.T) {
	t.Run("DropsMalformedSlugsAndSyncsTopRecommendations", func(t *testing.T) {
		raw := json.RawMessage(`{
			"candidates": [
				{"name": "inferprims", "strength": "strong"},
				{"name": "veroprism s", "strength": "moderate"},
				{"name": "InferPrims", "strength": "moderate"},
				{"name": "verdprims", "strength": "strong"}
			],
			"top_recommendations": [
				{"name": "inferprims", "why": "clean"},
				{"name": "veroprism s", "why": "malformed"},
				{"name": "InferPrims", "why": "case-insensitive"}
			],
			"extra": true
		}`)

		out, dropped, err := sanitizeGenerateCandidates(raw, "ailink/v0/name-alternatives-response")
		require.NoError(t, err)
		require.Equal(t, []string{"veroprism s", "veroprism s"}, dropped)

		var parsed struct {
			Candidates         []struct{ Name string } `json:"candidates"`
			TopRecommendations []struct{ Name string } `json:"top_recommendations"`
			Extra              bool                    `json:"extra"`
		}
		require.NoError(t, json.Unmarshal(out, &parsed))
		require.True(t, parsed.Extra)
		require.Len(t, parsed.Candidates, 3)
		require.Equal(t, "inferprims", parsed.Candidates[0].Name)
		require.Equal(t, "InferPrims", parsed.Candidates[1].Name)
		require.Equal(t, "verdprims", parsed.Candidates[2].Name)
		require.Len(t, parsed.TopRecommendations, 2)
		require.Equal(t, "inferprims", parsed.TopRecommendations[0].Name)
		require.Equal(t, "InferPrims", parsed.TopRecommendations[1].Name)
	})

	t.Run("FiltersInvalidOrOrphanRecommendationsEvenWhenCandidatesValid", func(t *testing.T) {
		raw := json.RawMessage(`{
			"candidates": [{"name": "good"}],
			"top_recommendations": [
				{"name": "good", "why": "valid"},
				{"name": "bad slug", "why": "malformed"},
				{"name": "ghost", "why": "not in candidates"},
				"not-an-object"
			]
		}`)

		out, dropped, err := sanitizeGenerateCandidates(raw, "ailink/v0/name-alternatives-response")
		require.NoError(t, err)
		require.Equal(t, []string{"bad slug", "<malformed>"}, dropped)

		var parsed struct {
			TopRecommendations []struct{ Name string } `json:"top_recommendations"`
		}
		require.NoError(t, json.Unmarshal(out, &parsed))
		require.Len(t, parsed.TopRecommendations, 1)
		require.Equal(t, "good", parsed.TopRecommendations[0].Name)
	})

	t.Run("DropsUndecodableMalformedCandidateEntries", func(t *testing.T) {
		raw := json.RawMessage(`{
			"candidates": [
				{"name": "good"},
				"bare-string",
				42,
				["array"],
				null,
				{"name": 123},
				{}
			]
		}`)

		out, dropped, err := sanitizeGenerateCandidates(raw, "ailink/v0/name-alternatives-response")
		require.NoError(t, err)
		require.Len(t, dropped, 6)

		var parsed struct {
			Candidates []struct{ Name string } `json:"candidates"`
		}
		require.NoError(t, json.Unmarshal(out, &parsed))
		require.Len(t, parsed.Candidates, 1)
		require.Equal(t, "good", parsed.Candidates[0].Name)
	})

	t.Run("ReturnsErrorWhenAllCandidatesInvalid", func(t *testing.T) {
		raw := json.RawMessage(`{
			"candidates": [
				{"name": "bad one"},
				{"name": "bad_two"}
			]
		}`)

		_, dropped, err := sanitizeGenerateCandidates(raw, "ailink/v0/name-alternatives-response")
		require.Error(t, err)
		require.Equal(t, []string{"bad one", "bad_two"}, dropped)
	})

	t.Run("ShortDomainFinderAllowsDomainHacksAndFiltersDomainRecommendations", func(t *testing.T) {
		raw := json.RawMessage(`{
			"candidates": [
				{"name": "del.icio", "pattern": "tld_hack"},
				{"name": "xYz", "pattern": "CVC"},
				{"name": "bad name", "pattern": "other"}
			],
			"top_recommendations": [
				{"domain": "del.icio.us", "why": "domain hack"},
				{"domain": "xYz.sh", "why": "short"},
				{"domain": "bad name.sh", "why": "malformed"},
				{"domain": "ghost.io", "why": "unlisted"}
			]
		}`)

		out, dropped, err := sanitizeGenerateCandidates(raw, shortDomainFinderSchemaRef)
		require.NoError(t, err)
		require.Equal(t, []string{"bad name", "bad name.sh"}, dropped)

		var parsed struct {
			Candidates         []struct{ Name string }   `json:"candidates"`
			TopRecommendations []struct{ Domain string } `json:"top_recommendations"`
		}
		require.NoError(t, json.Unmarshal(out, &parsed))
		require.Len(t, parsed.Candidates, 2)
		require.Equal(t, "del.icio", parsed.Candidates[0].Name)
		require.Equal(t, "xYz", parsed.Candidates[1].Name)
		require.Len(t, parsed.TopRecommendations, 2)
		require.Equal(t, "del.icio.us", parsed.TopRecommendations[0].Domain)
		require.Equal(t, "xYz.sh", parsed.TopRecommendations[1].Domain)
	})

	t.Run("RejectsCaseAliasItemAndEnvelopeKeys", func(t *testing.T) {
		raw := json.RawMessage(`{
			"candidates": [
				{"name": "good"},
				{"name": "sneaky", "Name": "bad slug"}
			],
			"CANDIDATES": [{"name": "bypassed slug"}],
			"top_recommendations": [
				{"name": "good", "why": "clean"},
				{"name": "good", "Name": "bad slug", "why": "alias bypass"}
			],
			"TOP_RECOMMENDATIONS": [{"name": "bypassed rec"}]
		}`)

		out, dropped, err := sanitizeGenerateCandidates(raw, "ailink/v0/name-alternatives-response")
		require.NoError(t, err)
		require.Equal(t, []string{"<malformed>", "<malformed>"}, dropped)

		var parsed generateNameAlternativesResult
		require.NoError(t, json.Unmarshal(out, &parsed))
		require.Len(t, parsed.Candidates, 1)
		require.Equal(t, "good", parsed.Candidates[0].Name)
		require.Len(t, parsed.TopRecommendations, 1)
		require.Equal(t, "good", parsed.TopRecommendations[0].Name)

		var rawMap map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(out, &rawMap))
		require.NotContains(t, rawMap, "CANDIDATES")
		require.NotContains(t, rawMap, "TOP_RECOMMENDATIONS")
	})

	t.Run("PreservesRawWhenAllValid", func(t *testing.T) {
		raw := json.RawMessage(`{"candidates":[{"name":"inferprims"}]}`)
		out, dropped, err := sanitizeGenerateCandidates(raw, "ailink/v0/name-alternatives-response")
		require.NoError(t, err)
		require.Empty(t, dropped)
		require.Equal(t, string(raw), string(out))
	})
}
