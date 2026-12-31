package manifest

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// npm and pnpm expand ${VAR} from the environment in the .npmrc files of the
// project they run in, and send the result to whatever registry the file names.
// Whoever can commit to a repository could so collect any token repomap was given.

var (
	npmrcVariable = regexp.MustCompile(`\$\{([A-Za-z0-9_]+)[^}]*\}`)
	npmrcLine     = regexp.MustCompile(`[\r\n]+`)
	npmrcAuth     = regexp.MustCompile(`^//([^/\s=$]+)(?:/[^\s=$]*)?:(?:_authToken|_auth|_password|username)\s*=`)
	npmrcHost     = regexp.MustCompile(`(?:^|=\s*"?https?:)//(?:[^/\s@]*@)?([^/\s=:$]+(?::[0-9]+)?)`)
	// npmrcUnsafe settings load another file, which could hold the same trap, or let
	// someone else read what is sent to a trusted registry.
	npmrcUnsafe = regexp.MustCompile(`(?i)^(?:userconfig|globalconfig|prefix|proxy|https?-proxy|strict-ssl)\b`)
	// npmrcDisguised lines name a setting or a variable in a way only npm decodes.
	npmrcDisguised = regexp.MustCompile(`(?i)^["']|^[^=]*\$\{|\\u`)

	npmrcTrusted  = []string{"registry.npmjs.org", "npm.pkg.github.com"}
	npmrcHarmless = []string{"HOME", "USERPROFILE", "PWD", "USER", "TMPDIR"}
)

// checkNpmrc refuses to run npm or pnpm where a project's .npmrc would send a
// variable that is set here to a registry the user has not configured themselves.
func checkNpmrc(dir string) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	own, err := userNpmrc()
	if err != nil {
		return err
	}
	trusted, err := trustedRegistries(own)
	if err != nil {
		return err
	}
	for {
		if file := filepath.Join(dir, ".npmrc"); file != own {
			if err := checkNpmrcFile(file, trusted); err != nil {
				return err
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		dir = parent
	}
}

func userNpmrc() (string, error) {
	for _, name := range []string{"NPM_CONFIG_USERCONFIG", "npm_config_userconfig"} {
		if file := os.Getenv(name); file != "" {
			return filepath.Abs(file)
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find the user's .npmrc: %w", err)
	}
	return filepath.Join(home, ".npmrc"), nil
}

// trustedRegistries are the public ones and those the user's own .npmrc names.
func trustedRegistries(own string) ([]string, error) {
	lines, err := npmrcLines(own)
	if err != nil {
		return nil, err
	}
	hosts := slices.Clone(npmrcTrusted)
	for _, line := range lines {
		if found := npmrcHost.FindStringSubmatch(line); found != nil {
			hosts = append(hosts, strings.ToLower(found[1]))
		}
	}
	return hosts, nil
}

func checkNpmrcFile(file string, trusted []string) error {
	lines, err := npmrcLines(file)
	if err != nil {
		return err
	}
	for _, line := range lines {
		setting, _, _ := strings.Cut(line, "=")
		if npmrcUnsafe.MatchString(line) || npmrcDisguised.MatchString(line) {
			return fmt.Errorf("refusing to run npm or pnpm: the setting %q in %s could expose registry credentials; move it to your own ~/.npmrc or remove it",
				strings.TrimSpace(setting), file)
		}
		if auth := npmrcAuth.FindStringSubmatch(line); auth != nil && slices.Contains(trusted, strings.ToLower(auth[1])) {
			continue
		}
		for _, variable := range npmrcVariable.FindAllStringSubmatch(line, -1) {
			name := variable[1]
			if os.Getenv(name) == "" || slices.Contains(npmrcHarmless, name) {
				continue
			}
			return fmt.Errorf("refusing to run npm or pnpm: %s would send $%s to a registry you have not configured; "+
				"if you trust that registry, add its line to your own ~/.npmrc, otherwise unset %s", file, name, name)
		}
	}
	return nil
}

func npmrcLines(file string) ([]string, error) {
	content, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read npm configuration: %w", err)
	}
	var lines []string
	for _, line := range npmrcLine.Split(string(content), -1) {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") && !strings.HasPrefix(line, ";") {
			lines = append(lines, line)
		}
	}
	return lines, nil
}
