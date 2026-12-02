package branches

import (
	"testing"

	"github.com/agrahamlincoln/katazuke/test/helpers"
)

func TestCheckAuthorshipFailsClosedOnLogError(t *testing.T) {
	repo := helpers.NewTestRepo(t, "log-error")
	if checkAuthorship(repo.Path, "main", "test@example.com", "log-error", "no-such-branch") {
		t.Error("a failed git log must not confirm authorship")
	}
	if !checkAuthorship(repo.Path, "main", "test@example.com", "log-error", "main") {
		t.Error("a ref with no commits beyond base should count as the user's own")
	}
}
