package engram

import (
	"strings"
	"testing"
)

// Engram matches words, so a search in the user's language misses memories
// written in another one. The agent has to choose and translate the keywords.
func TestProtocolAsksForKeywordsInTheLanguageOfTheMemories(t *testing.T) {
	for name, rendered := range map[string]string{"full": protocolFull(), "codex instructions": codexInstructions()} {
		t.Run(name, func(t *testing.T) {
			for _, want := range []string{
				"call `mem_search` with 2-3 keywords in the language of the memories",
				"call `mem_search` the same way to check for prior work before responding",
			} {
				if !strings.Contains(rendered, want) {
					t.Errorf("protocol is missing %q", want)
				}
			}
			if strings.Contains(rendered, "keywords from their message") {
				t.Error("protocol still asks for the user's own words")
			}
		})
	}
}
