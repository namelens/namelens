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

	_, err = resolveBatchFile([]string{"a.txt"}, "b.txt")
	require.Error(t, err)

	_, err = resolveBatchFile(nil, "")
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
				{"name": "BadCase", "strength": "weak"},
				{"name": "verdprims", "strength": "strong"}
			],
			"top_recommendations": [
				{"name": "inferprims", "why": "clean"},
				{"name": "veroprism s", "why": "malformed"}
			],
			"extra": true
		}`)

		out, dropped := sanitizeGenerateCandidates(raw)
		require.Equal(t, []string{"veroprism s", "BadCase"}, dropped)

		var parsed struct {
			Candidates         []struct{ Name string } `json:"candidates"`
			TopRecommendations []struct{ Name string } `json:"top_recommendations"`
			Extra              bool                    `json:"extra"`
		}
		require.NoError(t, json.Unmarshal(out, &parsed))
		require.True(t, parsed.Extra)
		require.Len(t, parsed.Candidates, 2)
		require.Equal(t, "inferprims", parsed.Candidates[0].Name)
		require.Equal(t, "verdprims", parsed.Candidates[1].Name)
		require.Len(t, parsed.TopRecommendations, 1)
		require.Equal(t, "inferprims", parsed.TopRecommendations[0].Name)
	})

	t.Run("PreservesRawWhenAllValid", func(t *testing.T) {
		raw := json.RawMessage(`{"candidates":[{"name":"inferprims"}]}`)
		out, dropped := sanitizeGenerateCandidates(raw)
		require.Empty(t, dropped)
		require.Equal(t, string(raw), string(out))
	})
}
