package prompt

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSuitabilityPromptPenalizesDescriptiveness(t *testing.T) {
	prompts, err := LoadDefaults()
	require.NoError(t, err)

	reg, err := NewRegistry(prompts)
	require.NoError(t, err)

	def, err := reg.Get("name-suitability")
	require.NoError(t, err)
	require.NotNil(t, def)

	lower := strings.ToLower(def.Config.SystemTemplate)
	require.Contains(t, lower, "descriptiveness is a registrability penalty, not a positive",
		"suitability prompt must explicitly penalize descriptiveness in trademark contexts")
	require.Contains(t, lower, "cap merely descriptive names below 70")
	require.Contains(t, lower, "deterministic availability checks")
}
