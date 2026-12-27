package agent

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"github.com/patriceckhart/zot/packages/continuous"
)

// maxHostConfigBytes bounds token and policy input of a host.
const maxHostConfigBytes = 1 << 20

var envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\*?$`)

func readBounded(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxHostConfigBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxHostConfigBytes {
		return nil, fmt.Errorf("larger than %d bytes", maxHostConfigBytes)
	}
	return data, nil
}

// loadTokensFD reads host tokens in the token file format from a descriptor
// inherited from the parent process, then closes it. The tokens never appear
// in a file, an argument, or the environment.
func loadTokensFD(fd int) (map[string]continuous.Role, error) {
	f, err := inheritedFile(fd)
	if err != nil {
		return nil, fmt.Errorf("--token-fd %d: %w", fd, err)
	}
	defer f.Close()
	data, err := readBounded(f)
	if err != nil {
		return nil, fmt.Errorf("--token-fd %d: %w", fd, err)
	}
	return parseTokens(data, fmt.Sprintf("--token-fd %d", fd))
}

func loadApprovalPolicy(path string) (*continuous.ApprovalPolicy, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("approval policy: %w", err)
	}
	defer f.Close()
	data, err := readBounded(f)
	if err != nil {
		return nil, fmt.Errorf("approval policy %s: %w", path, err)
	}
	policy, err := continuous.ParseApprovalPolicy(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &policy, nil
}

// hostCredentialPaths are the files holding zot credentials, plus the
// host's own store with its tokens.
func hostCredentialPaths(store string) []string {
	home := ZotHome()
	return []string{AuthPath(), filepath.Join(home, "mcp-auth.json"), filepath.Join(home, "bot.json"), store}
}
