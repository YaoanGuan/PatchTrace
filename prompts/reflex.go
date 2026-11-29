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

// reflexOptimizeTemplate is the embedded reflex bypass-optimizer prompt.
//
//go:embed reflex/optimize.md
var reflexOptimizeTemplate string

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

// ReflexOptimizePrompt renders the reflex bypass-optimizer prompt for one
// active reflex and its recent run examples. The examples argument is already
// formatted as one line per run; this function performs no formatting.
func ReflexOptimizePrompt(name, signature, source, examples string) string {
	return strings.NewReplacer(
		"{{NAME}}", name,
		"{{SIGNATURE}}", signature,
		"{{SOURCE}}", source,
		"{{EXAMPLES}}", examples,
	).Replace(reflexOptimizeTemplate)
}
