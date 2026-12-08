package unit_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/melmut-42/ft_transcendence/backend/shared/config"
)

const fileVarSecret = "postgres://svc:s3cret-password@postgres:5432/app"

func writeFileVar(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "database_url")
	if err := os.WriteFile(path, []byte(content), 0o400); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestFromFilesFillsTheVariable checks that NAME_FILE becomes NAME, trimmed.
func TestFromFilesFillsTheVariable(t *testing.T) {
	t.Setenv("FILEVAR_DATABASE_URL", "")
	t.Setenv("FILEVAR_DATABASE_URL_FILE", writeFileVar(t, fileVarSecret+"\n"))
	if err := config.FromFiles("FILEVAR_DATABASE_URL"); err != nil {
		t.Fatalf("FromFiles: %v", err)
	}
	if got := os.Getenv("FILEVAR_DATABASE_URL"); got != fileVarSecret {
		t.Fatalf("FILEVAR_DATABASE_URL = %q", got)
	}
}

// TestFromFilesLeavesUnsetFilesAlone checks that a plain variable still works.
func TestFromFilesLeavesUnsetFilesAlone(t *testing.T) {
	t.Setenv("FILEVAR_DATABASE_URL", "plain")
	t.Setenv("FILEVAR_DATABASE_URL_FILE", "")
	if err := config.FromFiles("FILEVAR_DATABASE_URL"); err != nil {
		t.Fatalf("FromFiles: %v", err)
	}
	if got := os.Getenv("FILEVAR_DATABASE_URL"); got != "plain" {
		t.Fatalf("FILEVAR_DATABASE_URL = %q", got)
	}
}

// TestFromFilesRejects checks every refusal names the variable, never the path
// or the contents.
func TestFromFilesRejects(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "secret-path-that-does-not-exist")
	for _, tt := range []struct {
		name, plain, file, want string
	}{
		{"both set", "plain", writeFileVar(t, fileVarSecret), "FILEVAR_DATABASE_URL and FILEVAR_DATABASE_URL_FILE must not both be set"},
		{"unreadable", "", missing, "FILEVAR_DATABASE_URL_FILE could not be read"},
		{"empty", "", writeFileVar(t, " \n"), "FILEVAR_DATABASE_URL_FILE names an empty file"},
		{"too large", "", writeFileVar(t, strings.Repeat("x", 5000)), "FILEVAR_DATABASE_URL_FILE names a file that is too large"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("FILEVAR_DATABASE_URL", tt.plain)
			t.Setenv("FILEVAR_DATABASE_URL_FILE", tt.file)
			err := config.FromFiles("FILEVAR_DATABASE_URL")
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
			if strings.Contains(err.Error(), tt.file) || strings.Contains(err.Error(), "s3cret") {
				t.Fatalf("error leaks the path or the value: %v", err)
			}
		})
	}
}
