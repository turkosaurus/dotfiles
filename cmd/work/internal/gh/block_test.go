package gh

import (
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestMain blocks every way out to GitHub, so a test of this package
// can never make a real call.
func TestMain(m *testing.M) {
	Block(func(entry string) {
		panic(fmt.Sprintf("gh: %s reached without a fake", entry))
	})
	os.Exit(m.Run())
}

// blockedEntry runs call and returns the entry Block reported, or "".
func blockedEntry(call func()) (entry string) {
	saved := blocked
	defer func() { blocked = saved }()
	blocked = func(e string) { entry = e }
	call()
	return entry
}

func TestBlockCoversEveryEntry(t *testing.T) {
	const issue = "https://github.com/o/r/issues/1"
	const pr = "https://github.com/o/r/pull/2"
	cases := map[string]struct {
		call  func() error
		entry string
	}{
		"Issue": {func() error { _, _, err := Issue(issue); return err }, "graphql client"},
		"PR":    {func() error { _, _, err := PR(pr); return err }, "graphql client"},
		"PRForBranch": {func() error {
			_, err := PRForBranch("o", "r", "b")
			return err
		}, "graphql client"},
		"OpenPRs": {func() error { _, err := OpenPRs(); return err }, "graphql client"},
		"Login":   {func() error { _, err := Login(); return err }, "graphql client"},
		"SprintItems": {func() error {
			_, err := SprintItems("o", 1, []string{"a"}, nil)
			return err
		}, "graphql client"},
		"rateLimitReset": {func() error {
			if !rateLimitReset().IsZero() {
				return nil
			}
			return errBlocked
		}, "rest client"},
		"Body":    {func() error { _, err := Body(issue); return err }, "gh issue view"},
		"SetBody": {func() error { return SetBody(pr, "x") }, "gh pr edit"},
	}
	for name, c := range cases {
		var err error
		got := blockedEntry(func() { err = c.call() })
		assert.Equal(t, c.entry, got, "%s: guard did not fire", name)
		assert.Error(t, err, "%s: blocked call succeeded", name)
	}
}

func TestBlockPanicsByDefault(t *testing.T) {
	assert.PanicsWithValue(t, "gh: graphql client reached without a fake",
		func() { _, _ = OpenPRs() })
}
