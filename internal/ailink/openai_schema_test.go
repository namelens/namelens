package ailink

import (
	"path/filepath"
	"testing"

	"github.com/fulmenhq/gofulmen/schema"
	"github.com/stretchr/testify/require"

	"github.com/namelens/namelens/internal/ailink/prompt"
)

func TestOpenAISchemaForPromptExpandsRefAndEnforcesStrictObjectRules(t *testing.T) {
	catalog := schema.NewCatalog(filepath.Join("..", "..", "schemas"))

	def := &prompt.Prompt{Config: prompt.Config{Slug: "name-availability", ResponseSchema: map[string]any{"$ref": "ailink/v0/search-response"}}}
	result := openAISchemaForPrompt(def, catalog)
	require.NotNil(t, result)
	require.Nil(t, result["$id"])
	require.Nil(t, result["$schema"])
	require.Equal(t, false, result["additionalProperties"])

	props, ok := result["properties"].(map[string]any)
	require.True(t, ok)
	req, ok := result["required"].([]any)
	require.True(t, ok)
	require.Len(t, req, len(props))

	defs := result["$defs"].(map[string]any)
	mentionDef := defs["mention"].(map[string]any)
	require.Equal(t, false, mentionDef["additionalProperties"])
	mentionProps := mentionDef["properties"].(map[string]any)
	urlProp := mentionProps["url"].(map[string]any)
	_, hasURIFormat := urlProp["format"]
	require.False(t, hasURIFormat, "unsupported OpenAI format 'uri' should be stripped")
	dateProp := mentionProps["date"].(map[string]any)
	require.Equal(t, "date-time", dateProp["format"], "supported format 'date-time' should be preserved")
}

func TestOpenAISchemaForPromptSkipsStrictSchemaForOpenExtensionPrompts(t *testing.T) {
	catalog := schema.NewCatalog(filepath.Join("..", "..", "schemas"))

	for _, slug := range []string{"brand-proposal", "domain-content"} {
		def := &prompt.Prompt{Config: prompt.Config{Slug: slug, ResponseSchema: map[string]any{"$ref": "ailink/v0/search-response"}}}
		require.Nil(t, openAISchemaForPrompt(def, catalog), "prompt %s should not be closed into strict json_schema", slug)
	}
}
