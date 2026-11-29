package prompts

import (
	_ "embed"
	"strings"
)

// reflexGenerateTemplate is the embedded reflex generation prompt. Keeping the
// prompt text in markdown lets it evolve without touching Go code; the two
// placeholders are filled by ReflexGeneratePrompt.
//
//go:embed reflex/generate.md
var reflexGenerateTemplate string

// ReflexGeneratePrompt renders the reflex generation prompt for the given
// decision signature and de-identified claim example. The template must be
// present at build time (it is embedded), so missing placeholders silently
// leave the text unchanged rather than erroring.
func ReflexGeneratePrompt(signature, example string) string {
	return strings.NewReplacer(
		"{{SIGNATURE}}", signature,
		"{{EXAMPLE}}", example,
	).Replace(reflexGenerateTemplate)
}
