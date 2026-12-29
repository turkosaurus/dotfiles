package gh

import (
	"errors"
	"os/exec"

	"github.com/cli/go-gh/v2/pkg/api"
)

// blocked, when set, is told the name of each GitHub entry reached,
// which then fails with errBlocked; see Block.
var blocked func(entry string)

// errBlocked is the error a blocked GitHub entry returns.
var errBlocked = errors.New("github access is blocked")

// Block makes every later GitHub client constructor and gh command fail.
// Each first calls fail with the entry's name, so a test's TestMain can
// make a test that reaches GitHub without a fake fail loudly.
// It is meant for TestMain only: it is not safe to call concurrently
// with a GitHub call.
func Block(fail func(entry string)) {
	blocked = fail
}

// graphQLClient is the only way this package builds a GraphQL client.
func graphQLClient() (*api.GraphQLClient, error) {
	if blocked != nil {
		blocked("graphql client")
		return nil, errBlocked
	}
	return api.DefaultGraphQLClient()
}

// restClient is the only way this package builds a REST client.
func restClient() (*api.RESTClient, error) {
	if blocked != nil {
		blocked("rest client")
		return nil, errBlocked
	}
	return api.DefaultRESTClient()
}

// ghCommand is the only way this package runs the gh CLI. A blocked
// command fails to start.
func ghCommand(kind, verb string, args ...string) *exec.Cmd {
	cmd := exec.Command("gh", append([]string{kind, verb}, args...)...)
	if blocked != nil {
		blocked("gh " + kind + " " + verb)
		cmd.Err = errBlocked
	}
	return cmd
}
