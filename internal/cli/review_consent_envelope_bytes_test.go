package cli

import (
	"os"
	"path/filepath"
	"testing"
)

// TestPublishedConsentFixturesMatchTheirSchemas keeps the consent envelopes
// usable as published contract data: START no longer emits them, but existing
// hosts still parse them from an older gentle-ai. Their exact bytes are pinned
// by the review provider artifact digests.
func TestPublishedConsentFixturesMatchTheirSchemas(t *testing.T) {
	for _, tt := range []struct{ version, fixture, schema string }{
		{version: "v1", fixture: "consent.fixture.json", schema: "consent.schema.json"},
		{version: "v2", fixture: "consent.fixture.json", schema: "consent.schema.json"},
		{version: "v2", fixture: "consent-v3.fixture.json", schema: "consent-v3.schema.json"},
	} {
		t.Run(tt.version+"/"+tt.fixture, func(t *testing.T) {
			payload, err := os.ReadFile(filepath.Join("..", "..", "contracts", "review-integration", tt.version, "fixtures", tt.fixture))
			if err != nil {
				t.Fatal(err)
			}
			validatePublishedReviewSchema(t, compileWholePublishedReviewSchema(t, tt.version, tt.schema), payload)
		})
	}
}
