package integration

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestStandaloneBinaryVersionAndCommandsWorkOutsideRepo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("standalone binary copy/exec test is unix-focused")
	}
	goModPathBytes, err := exec.Command("go", "env", "GOMOD").Output()
	if err != nil {
		t.Fatalf("go env GOMOD: %v", err)
	}
	goModPath := strings.TrimSpace(string(goModPathBytes))
	if goModPath == "" {
		t.Fatalf("go env GOMOD returned empty")
	}
	repoRoot := filepath.Dir(goModPath)

	versionBytes, err := os.ReadFile(filepath.Join(repoRoot, "VERSION"))
	if err != nil {
		t.Fatalf("read VERSION: %v", err)
	}
	expectedVersion := strings.TrimSpace(string(versionBytes))
	if expectedVersion == "" {
		t.Fatal("VERSION file is empty")
	}

	buildDir := t.TempDir()
	binaryPath := filepath.Join(buildDir, "namelens")

	ldflags := fmt.Sprintf("-X main.version=%s -X main.commit=integration-test -X main.buildDate=integration-test", expectedVersion)
	build := exec.Command("go", "build", "-ldflags", ldflags, "-o", binaryPath, "./cmd/namelens")
	build.Dir = repoRoot
	build.Env = append(os.Environ(), "CGO_ENABLED=1", "GOENV=off", "GOFLAGS=")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, string(out))
	}

	// Verify standalone binary has no dynamic dependency on FFI libs or embedded RPATHs.
	switch runtime.GOOS {
	case "darwin":
		out, err := exec.Command("otool", "-L", binaryPath).CombinedOutput()
		if err != nil {
			t.Fatalf("otool -L failed: %v\n%s", err, string(out))
		}
		s := string(out)
		lower := strings.ToLower(s)
		for _, forbidden := range []string{"sysprims", "docprims", "@rpath", "@loader_path", "@executable_path", "/opt/homebrew", "/usr/local/lib"} {
			if strings.Contains(lower, forbidden) {
				t.Fatalf("standalone binary must not dynamically link %q:\n%s", forbidden, s)
			}
		}
		loadCmds, err := exec.Command("otool", "-l", binaryPath).CombinedOutput()
		if err != nil {
			t.Fatalf("otool -l failed: %v\n%s", err, string(loadCmds))
		}
		if strings.Contains(string(loadCmds), "cmd LC_RPATH") {
			t.Fatalf("standalone binary must not embed LC_RPATH:\n%s", string(loadCmds))
		}
	case "linux":
		out, err := exec.Command("ldd", binaryPath).CombinedOutput()
		if err != nil {
			t.Fatalf("ldd failed: %v\n%s", err, string(out))
		}
		s := string(out)
		lower := strings.ToLower(s)
		for _, forbidden := range []string{"sysprims", "docprims", "not found"} {
			if strings.Contains(lower, forbidden) {
				t.Fatalf("standalone binary must not dynamically link %q:\n%s", forbidden, s)
			}
		}
		dyn, err := exec.Command("readelf", "-d", binaryPath).CombinedOutput()
		if err != nil {
			t.Fatalf("readelf -d failed: %v\n%s", err, string(dyn))
		}
		dynStr := string(dyn)
		if strings.Contains(dynStr, "(RPATH)") || strings.Contains(dynStr, "(RUNPATH)") {
			t.Fatalf("standalone binary must not embed DT_RPATH/DT_RUNPATH:\n%s", dynStr)
		}
	}

	outside := t.TempDir()
	copiedBinary := filepath.Join(outside, "namelens")

	// Use a direct file copy to avoid relying on platform-specific tools.
	data, err := os.ReadFile(binaryPath)
	if err != nil {
		t.Fatalf("read built binary: %v", err)
	}
	if err := os.WriteFile(copiedBinary, data, 0o755); err != nil {
		t.Fatalf("write copied binary: %v", err)
	}

	cmdEnv := append(os.Environ(),
		"HOME="+outside,
		"XDG_CONFIG_HOME="+filepath.Join(outside, "xdg-config"),
		"XDG_CACHE_HOME="+filepath.Join(outside, "xdg-cache"),
		"XDG_DATA_HOME="+filepath.Join(outside, "xdg-data"),
	)

	version := exec.Command(copiedBinary, "version")
	version.Dir = outside
	version.Env = cmdEnv
	versionOut, err := version.CombinedOutput()
	if err != nil {
		t.Fatalf("version failed: %v\n%s", err, string(versionOut))
	}
	if strings.Contains(string(versionOut), " dev") {
		t.Fatalf("version output should not fall back to dev: %s", string(versionOut))
	}
	if !strings.Contains(string(versionOut), "namelens "+expectedVersion) {
		t.Fatalf("version output mismatch, expected %q in %q", "namelens "+expectedVersion, strings.TrimSpace(string(versionOut)))
	}

	envInfo := exec.Command(copiedBinary, "envinfo")
	envInfo.Dir = outside
	envInfo.Env = cmdEnv
	envInfoOut, err := envInfo.CombinedOutput()
	if err != nil {
		t.Fatalf("envinfo failed: %v\n%s", err, string(envInfoOut))
	}
	if strings.Contains(string(envInfoOut), "Config load failed") {
		t.Fatalf("envinfo indicates config loading failed outside repo: %s", string(envInfoOut))
	}

	// Verify the binary works when CWD is inside an unrelated git repository.
	// This catches the bug where findProjectRoot() finds the wrong repo's root
	// and then fails loading namelens defaults from that foreign tree.
	foreignRepo := filepath.Join(outside, "other-project")
	if err := os.MkdirAll(foreignRepo, 0o755); err != nil {
		t.Fatalf("create foreign repo dir: %v", err)
	}
	gitInit := exec.Command("git", "init")
	gitInit.Dir = foreignRepo
	if out, err := gitInit.CombinedOutput(); err != nil {
		t.Fatalf("git init foreign repo: %v\n%s", err, string(out))
	}

	envInfoForeign := exec.Command(copiedBinary, "envinfo")
	envInfoForeign.Dir = foreignRepo
	envInfoForeign.Env = cmdEnv
	envInfoForeignOut, err := envInfoForeign.CombinedOutput()
	if err != nil {
		t.Fatalf("envinfo in foreign repo failed: %v\n%s", err, string(envInfoForeignOut))
	}
	if strings.Contains(string(envInfoForeignOut), "Config load failed") {
		t.Fatalf("envinfo failed inside foreign repo (should use embedded defaults): %s", string(envInfoForeignOut))
	}
}
