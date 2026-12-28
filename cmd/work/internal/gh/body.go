package gh

import (
	"fmt"
	"os/exec"
	"regexp"
	"strings"
)

// IssueURLRe matches a GitHub issue URL, the form `work new` turns into
// a stub.
var IssueURLRe = regexp.MustCompile(`^https://github\.com/[^/]+/[^/]+/issues/\d+/?$`)

// PRURLRe matches a GitHub pull request URL.
var PRURLRe = regexp.MustCompile(`^https://github\.com/[^/]+/[^/]+/pull/\d+/?$`)

// urlKind returns "pr" or "issue" for a GitHub URL.
func urlKind(url string) (string, error) {
	switch {
	case PRURLRe.MatchString(url):
		return "pr", nil
	case IssueURLRe.MatchString(url):
		return "issue", nil
	}
	return "", fmt.Errorf("not an issue or PR url: %q", url)
}

// Body reads the body of the issue or PR at url.
func Body(url string) (string, error) {
	kind, err := urlKind(url)
	if err != nil {
		return "", fmt.Errorf("read body: %w", err)
	}
	out, err := exec.Command("gh", kind, "view", url,
		"--json", "body", "--jq", ".body").Output()
	if err != nil {
		return "", fmt.Errorf("gh %s view %s: %w", kind, url, err)
	}
	// --jq adds one newline after the value.
	return strings.TrimSuffix(string(out), "\n"), nil
}

// SetBody replaces the body of the issue or PR at url.
func SetBody(url, body string) error {
	kind, err := urlKind(url)
	if err != nil {
		return fmt.Errorf("set body: %w", err)
	}
	cmd := exec.Command("gh", kind, "edit", url, "--body-file", "-")
	cmd.Stdin = strings.NewReader(body)
	// gh's message goes into the error, for the caller to show.
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("gh %s edit %s: %s: %w", kind, url,
			strings.TrimSpace(stderr.String()), err)
	}
	return nil
}
