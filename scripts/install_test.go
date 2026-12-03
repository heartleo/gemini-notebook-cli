// Package scripts tests the installers in this directory. Each test runs the
// real script against a fake release served from memory, so nothing contacts
// GitHub, and checks what ends up on disk.
package scripts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testVersion = "v0.0.0-installtest"
	binaryName  = "gemini-notebook-cli"
)

var (
	buildOnce sync.Once
	cliPath   string
	errCLI    error
	buildDir  string
)

func TestMain(m *testing.M) {
	code := m.Run()
	if buildDir != "" {
		_ = os.RemoveAll(buildDir)
	}
	os.Exit(code)
}

// cliBinary returns the program the fake release serves: a prebuilt one named
// by GEMINI_NOTEBOOK_CLI_TEST_BINARY (for running a cross-compiled test binary
// on a machine without Go), or one built from this module.
func cliBinary(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		if prebuilt := os.Getenv("GEMINI_NOTEBOOK_CLI_TEST_BINARY"); prebuilt != "" {
			cliPath = prebuilt
			return
		}
		goTool, err := exec.LookPath("go")
		if err != nil {
			errCLI = fmt.Errorf("no go tool to build the CLI: %w", err)
			return
		}
		buildDir, err = os.MkdirTemp("", "gnc-install-test-")
		if err != nil {
			errCLI = err
			return
		}
		out := filepath.Join(buildDir, binaryName)
		if runtime.GOOS == "windows" {
			out += ".exe"
		}
		cmd := exec.Command(goTool, "build", "-trimpath", "-ldflags", "-X main._version="+testVersion, "-o", out, "./cmd/gemini-notebook-cli")
		cmd.Dir = ".."
		if output, err := cmd.CombinedOutput(); err != nil {
			errCLI = fmt.Errorf("go build: %w\n%s", err, output)
			return
		}
		cliPath = out
	})
	if errCLI != nil {
		t.Skipf("cannot provide a CLI binary: %v", errCLI)
	}
	return cliPath
}

// release is a fake GitHub release: one binary, its checksum file, and a log of
// the paths that were requested.
type release struct {
	asset     string
	binary    []byte // served as the asset
	sums      []byte // served as SHA256SUMS.txt
	staleSums []byte // when set, served as SHA256SUMS.txt for the first request only
	notFound  bool   // answer 404 for the asset

	mu         sync.Mutex
	requests   []string
	sumsServed int
}

func sumLine(name string, data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]) + "  " + name + "\n"
}

// newRelease serves binary under asset, with a checksum file that lists the
// other platforms as well so the script has to pick its own line. The options
// change the release before the server starts: the handler reads its fields
// without a lock, so nothing may write them afterwards.
func newRelease(t *testing.T, asset string, binary []byte, options ...func(*release)) (*release, string) {
	t.Helper()
	r := makeRelease(asset, binary, options...)
	server := httptest.NewServer(http.HandlerFunc(r.serve))
	t.Cleanup(server.Close)
	return r, server.URL
}

func makeRelease(asset string, binary []byte, options ...func(*release)) *release {
	r := &release{asset: asset, binary: binary}
	sums := sumLine("gemini-notebook-cli-other-amd64", []byte("other")) + sumLine(asset, binary)
	r.sums = []byte(sums)
	for _, option := range options {
		option(r)
	}
	return r
}

// newTLSServer serves handler over HTTPS with the certificate that httptest
// builds in, and returns its URL and a file holding that certificate in PEM
// form, for a client that has to be told to trust it.
func newTLSServer(t *testing.T, handler http.Handler) (url, certFile string) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	certFile = filepath.Join(t.TempDir(), "server.pem")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(certFile, pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	return server.URL, certFile
}

// runTrusting runs the installer against a test server whose certificate no
// system trusts. The shell installer's downloaders read the certificate from
// the environment; for PowerShell the test sets the validation callback in the
// process before the script runs, so the script itself needs no test hook.
func runTrusting(t *testing.T, ins installer, env []string, certFile string) result {
	t.Helper()
	if ins.shell {
		return ins.run(t, append(env, "CURL_CA_BUNDLE="+certFile, "SSL_CERT_FILE="+certFile))
	}
	ps, err := exec.LookPath("powershell.exe")
	if err != nil {
		t.Skip("no Windows PowerShell")
	}
	// A script block would run on a network thread that has no runspace, so the
	// callback is compiled C#.
	command := "Add-Type -TypeDefinition 'using System.Net.Security; public static class TrustAll { public static RemoteCertificateValidationCallback Callback = delegate { return true; }; }'; " +
		"[Net.ServicePointManager]::ServerCertificateValidationCallback = [TrustAll]::Callback; " +
		"try { & ./install.ps1 } catch { Write-Output ('ERROR: ' + $_.Exception.Message); exit 1 }"
	return execute(t, env, ps, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", command)
}

func (r *release) serve(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	r.requests = append(r.requests, req.URL.Path)
	r.mu.Unlock()
	file := req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]
	switch {
	case file == "SHA256SUMS.txt":
		r.mu.Lock()
		r.sumsServed++
		first := r.sumsServed == 1
		r.mu.Unlock()
		if first && r.staleSums != nil {
			_, _ = w.Write(r.staleSums)
			return
		}
		_, _ = w.Write(r.sums)
	case file == r.asset && !r.notFound:
		_, _ = w.Write(r.binary)
	default:
		http.NotFound(w, req)
	}
}

func (r *release) paths() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.requests...)
}

type result struct {
	output string
	code   int
}

func execute(t *testing.T, env []string, name string, args ...string) result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = env
	output, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatalf("run %s: %v", name, err)
		}
		code = exit.ExitCode()
	}
	return result{output: string(output), code: code}
}

// installer is one script on one platform.
type installer struct {
	name   string
	asset  string
	target string // file name of the installed program
	run    func(t *testing.T, env []string, args ...string) result
	shell  bool
}

func installers(t *testing.T) []installer {
	t.Helper()
	var list []installer
	switch runtime.GOOS {
	case "linux", "darwin":
		sh, err := exec.LookPath("sh")
		if err == nil && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64") {
			list = append(list, installer{
				name:   "install.sh",
				asset:  binaryName + "-" + runtime.GOOS + "-" + runtime.GOARCH,
				target: binaryName,
				shell:  true,
				run: func(t *testing.T, env []string, args ...string) result {
					return execute(t, env, sh, append([]string{"install.sh"}, args...)...)
				},
			})
		}
	case "windows":
		ps, err := exec.LookPath("powershell.exe")
		if err == nil {
			list = append(list, installer{
				name:   "install.ps1",
				asset:  binaryName + "-windows-amd64.exe",
				target: binaryName + ".exe",
				run: func(t *testing.T, env []string, args ...string) result {
					base := []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", "install.ps1"}
					return execute(t, env, ps, append(base, args...)...)
				},
			})
		}
	}
	if len(list) == 0 {
		t.Skip("no installer can run on this platform")
	}
	return list
}

// environment is the process environment without any installer setting, plus
// the given variables. The shell script gets a throwaway HOME, and the
// PowerShell script is told to leave the user PATH alone.
func environment(ins installer, home string, extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GEMINI_NOTEBOOK_CLI_") && !(ins.shell && strings.HasPrefix(kv, "HOME=")) {
			env = append(env, kv)
		}
	}
	if ins.shell {
		env = append(env, "HOME="+home)
	} else {
		env = append(env, "GEMINI_NOTEBOOK_CLI_NO_PATH_UPDATE=1")
	}
	return append(env, extra...)
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		t.Fatal(err)
	}
	var names []string
	for _, e := range list {
		names = append(names, e.Name())
	}
	return names
}

func TestInstallsAndVerifiesTheDownload(t *testing.T) {
	t.Parallel()
	cli := readFile(t, cliBinary(t))
	for _, ins := range installers(t) {
		t.Run(ins.name, func(t *testing.T) {
			rel, base := newRelease(t, ins.asset, cli)
			dir := filepath.Join(t.TempDir(), "bin")
			res := ins.run(t, environment(ins, t.TempDir(), "GEMINI_NOTEBOOK_CLI_BASE_URL="+base, "GEMINI_NOTEBOOK_CLI_INSTALL_DIR="+dir))
			if res.code != 0 {
				t.Fatalf("exit %d: %s", res.code, res.output)
			}
			target := filepath.Join(dir, ins.target)
			if string(readFile(t, target)) != string(cli) {
				t.Fatal("the installed file is not the served binary")
			}
			if got := entries(t, dir); len(got) != 1 {
				t.Fatalf("install left extra files: %v", got)
			}
			for _, want := range []string{"/latest/download/" + ins.asset, "/latest/download/SHA256SUMS.txt"} {
				if !slices.Contains(rel.paths(), want) {
					t.Errorf("never requested %s; requested %v", want, rel.paths())
				}
			}
			ran := execute(t, os.Environ(), target, "--version")
			if ran.code != 0 || !strings.Contains(ran.output, testVersion) {
				t.Fatalf("installed program does not run: %+v", ran)
			}
			if !strings.Contains(res.output, "Checksum verified") || !strings.Contains(res.output, testVersion) {
				t.Errorf("output does not report the verification and the version: %s", res.output)
			}
		})
	}
}

func TestPinnedVersionIsFetchedFromItsOwnPath(t *testing.T) {
	t.Parallel()
	cli := readFile(t, cliBinary(t))
	for _, ins := range installers(t) {
		for _, version := range []string{"v0.1.0", "0.1.0", "v1.2.3-rc.1"} {
			t.Run(ins.name+"/"+version, func(t *testing.T) {
				rel, base := newRelease(t, ins.asset, cli)
				dir := t.TempDir()
				res := ins.run(t, environment(ins, t.TempDir(), "GEMINI_NOTEBOOK_CLI_BASE_URL="+base, "GEMINI_NOTEBOOK_CLI_INSTALL_DIR="+dir, "GEMINI_NOTEBOOK_CLI_VERSION="+version))
				if res.code != 0 {
					t.Fatalf("exit %d: %s", res.code, res.output)
				}
				tag := "v" + strings.TrimPrefix(version, "v")
				if !slices.Contains(rel.paths(), "/download/"+tag+"/"+ins.asset) {
					t.Fatalf("expected /download/%s/..., requested %v", tag, rel.paths())
				}
			})
		}
	}
}

func TestReplacesAnExistingInstall(t *testing.T) {
	t.Parallel()
	cli := readFile(t, cliBinary(t))
	for _, ins := range installers(t) {
		t.Run(ins.name, func(t *testing.T) {
			_, base := newRelease(t, ins.asset, cli)
			dir := t.TempDir()
			target := filepath.Join(dir, ins.target)
			if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
				t.Fatal(err)
			}
			res := ins.run(t, environment(ins, t.TempDir(), "GEMINI_NOTEBOOK_CLI_BASE_URL="+base, "GEMINI_NOTEBOOK_CLI_INSTALL_DIR="+dir))
			if res.code != 0 {
				t.Fatalf("exit %d: %s", res.code, res.output)
			}
			if string(readFile(t, target)) != string(cli) {
				t.Fatal("the old file was not replaced")
			}
			if got := entries(t, dir); len(got) != 1 {
				t.Fatalf("a staging file was left behind: %v", got)
			}
		})
	}
}

// On the Windows runner of CI, Windows PowerShell is started from PowerShell 7
// and Get-FileHash, a function of the Utility module, was not found, so the
// installer failed there although it passed everywhere else. The installer
// hashes with .NET instead and must not depend on module functions.
func TestPowerShellInstallerDoesNotUseGetFileHash(t *testing.T) {
	t.Parallel()
	number := 0
	for line := range strings.Lines(string(readFile(t, "install.ps1"))) {
		number++
		if code := strings.TrimSpace(line); !strings.HasPrefix(code, "#") && strings.Contains(code, "Get-FileHash") {
			t.Fatalf("install.ps1 line %d calls Get-FileHash; hash with System.Security.Cryptography.SHA256 instead", number)
		}
	}
}

func sumsRequests(rel *release) int {
	count := 0
	for _, p := range rel.paths() {
		if strings.HasSuffix(p, "/SHA256SUMS.txt") {
			count++
		}
	}
	return count
}

// With "latest", a release published between the two downloads pairs the
// binary of one release with the checksums of another. That is not tampering,
// so the installer starts over once. A pinned version cannot change under it,
// and a binary that really does not match still fails after the second try.
func TestLatestStartsOverOnceWhenTheReleaseChangesMidDownload(t *testing.T) {
	t.Parallel()
	cli := readFile(t, cliBinary(t))
	for _, ins := range installers(t) {
		stale := func() []byte { return []byte(sumLine(ins.asset, []byte("the previous release"))) }
		t.Run(ins.name+"/latest recovers", func(t *testing.T) {
			rel, base := newRelease(t, ins.asset, cli, func(r *release) { r.staleSums = stale() })
			dir := t.TempDir()
			res := ins.run(t, environment(ins, t.TempDir(), "GEMINI_NOTEBOOK_CLI_BASE_URL="+base, "GEMINI_NOTEBOOK_CLI_INSTALL_DIR="+dir))
			if res.code != 0 {
				t.Fatalf("exit %d: %s", res.code, res.output)
			}
			if string(readFile(t, filepath.Join(dir, ins.target))) != string(cli) {
				t.Fatal("the installed file is not the served binary")
			}
			if got := sumsRequests(rel); got != 2 {
				t.Errorf("the checksum file was fetched %d times, want 2", got)
			}
		})
		t.Run(ins.name+"/a pinned version does not start over", func(t *testing.T) {
			rel, base := newRelease(t, ins.asset, cli, func(r *release) { r.staleSums = stale() })
			dir := t.TempDir()
			res := ins.run(t, environment(ins, t.TempDir(), "GEMINI_NOTEBOOK_CLI_BASE_URL="+base, "GEMINI_NOTEBOOK_CLI_INSTALL_DIR="+dir, "GEMINI_NOTEBOOK_CLI_VERSION=v0.1.0"))
			if res.code == 0 || !strings.Contains(strings.ToLower(res.output), "checksum mismatch") {
				t.Fatalf("a pinned download that fails verification was accepted: %+v", res)
			}
			if got := sumsRequests(rel); got != 1 {
				t.Errorf("the checksum file was fetched %d times, want 1", got)
			}
			if got := entries(t, dir); len(got) != 0 {
				t.Errorf("files were installed: %v", got)
			}
		})
		t.Run(ins.name+"/a tampered binary still fails", func(t *testing.T) {
			_, base := newRelease(t, ins.asset, cli, func(r *release) { r.binary = append(append([]byte(nil), r.binary...), 'x') })
			dir := t.TempDir()
			res := ins.run(t, environment(ins, t.TempDir(), "GEMINI_NOTEBOOK_CLI_BASE_URL="+base, "GEMINI_NOTEBOOK_CLI_INSTALL_DIR="+dir))
			if res.code == 0 || !strings.Contains(strings.ToLower(res.output), "checksum mismatch") {
				t.Fatalf("a tampered download was accepted: %+v", res)
			}
			if got := entries(t, dir); len(got) != 0 {
				t.Errorf("files were installed: %v", got)
			}
		})
	}
}

// The HTTPS check looks at the base URL only, but a download can be redirected.
// GitHub does redirect release assets, to another HTTPS host, and that must keep
// working; a redirect to plain HTTP lets a network attacker swap the binary and
// its checksum, so it must be refused before anything is requested from there.
func TestRedirectsMustStayOnHTTPS(t *testing.T) {
	t.Parallel()
	cli := readFile(t, cliBinary(t))
	for _, ins := range installers(t) {
		// The server asked first serves the checksum file itself and sends the
		// asset on to redirectTo, or serves it too when that is nil.
		serveAt := func(t *testing.T, redirectTo func(file string) string) (base, certFile string) {
			direct := makeRelease(ins.asset, cli)
			return newTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if file := path.Base(r.URL.Path); file == ins.asset && redirectTo != nil {
					http.Redirect(w, r, redirectTo(file), http.StatusFound)
					return
				}
				direct.serve(w, r)
			}))
		}
		install := func(t *testing.T, base, certFile string) (result, string) {
			dir := filepath.Join(t.TempDir(), "bin")
			env := environment(ins, t.TempDir(), "GEMINI_NOTEBOOK_CLI_BASE_URL="+base, "GEMINI_NOTEBOOK_CLI_INSTALL_DIR="+dir)
			return runTrusting(t, ins, env, certFile), dir
		}
		// Without this, a failure below could be the test certificate being refused.
		control := func(t *testing.T) {
			base, certFile := serveAt(t, nil)
			if res, _ := install(t, base, certFile); res.code != 0 {
				t.Skipf("the test certificate cannot be trusted here: %s", res.output)
			}
		}

		t.Run(ins.name+"/to another https host is followed", func(t *testing.T) {
			control(t)
			other := makeRelease(ins.asset, cli)
			otherURL, _ := newTLSServer(t, http.HandlerFunc(other.serve))
			base, certFile := serveAt(t, func(file string) string { return otherURL + "/elsewhere/" + file })
			res, dir := install(t, base, certFile)
			if res.code != 0 {
				t.Fatalf("exit %d: %s", res.code, res.output)
			}
			if string(readFile(t, filepath.Join(dir, ins.target))) != string(cli) {
				t.Fatal("the installed file is not the served binary")
			}
			if got := other.paths(); len(got) != 1 {
				t.Errorf("the redirect target was asked %v, want the asset once", got)
			}
		})
		t.Run(ins.name+"/to plain http is refused", func(t *testing.T) {
			control(t)
			plain, plainURL := newRelease(t, ins.asset, cli)
			base, certFile := serveAt(t, func(file string) string { return plainURL + "/elsewhere/" + file })
			res, dir := install(t, base, certFile)
			if res.code == 0 {
				t.Fatalf("followed a redirect to plain http: %s", res.output)
			}
			if got := plain.paths(); len(got) != 0 {
				t.Errorf("the plain http server was asked: %v", got)
			}
			if got := entries(t, dir); len(got) != 0 {
				t.Errorf("files were installed: %v", got)
			}
		})
	}
}

// A terminal opened before an earlier install lacks the directory although the
// persistent user PATH already has it, so the PATH of the current session has
// to be brought up to date on its own, not only when the persistent one changed.
// The tests leave the persistent PATH alone and still expect the session to get it.
func TestPowerShellInstallerUpdatesThePathOfTheCurrentSession(t *testing.T) {
	t.Parallel()
	cli := readFile(t, cliBinary(t))
	for _, ins := range installers(t) {
		if ins.shell {
			continue
		}
		t.Run(ins.name, func(t *testing.T) {
			_, base := newRelease(t, ins.asset, cli)
			dir := filepath.Join(t.TempDir(), "bin")
			powershell, err := exec.LookPath("powershell.exe")
			if err != nil {
				t.Skip("no Windows PowerShell")
			}
			env := environment(ins, t.TempDir(), "GEMINI_NOTEBOOK_CLI_BASE_URL="+base, "GEMINI_NOTEBOOK_CLI_INSTALL_DIR="+dir)
			command := "& ./install.ps1; Write-Output ('SESSION-PATH=' + $env:Path)"
			res := execute(t, env, powershell, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", command)
			if res.code != 0 {
				t.Fatalf("exit %d: %s", res.code, res.output)
			}
			found := false
			for line := range strings.Lines(res.output) {
				if value, ok := strings.CutPrefix(strings.TrimSpace(line), "SESSION-PATH="); ok {
					for _, entry := range filepath.SplitList(value) {
						if strings.EqualFold(filepath.Clean(entry), filepath.Clean(dir)) {
							found = true
						}
					}
				}
			}
			if !found {
				t.Errorf("the session PATH does not contain %s: %s", dir, res.output)
			}
		})
	}
}

// A download that does not match its checksum must install nothing and leave
// an existing install untouched.
func TestRefusesADownloadThatFailsVerification(t *testing.T) {
	t.Parallel()
	cli := readFile(t, cliBinary(t))
	cases := []struct {
		name    string
		prepare func(r *release)
		want    string
	}{
		{"tampered binary", func(r *release) { r.binary = append(append([]byte(nil), r.binary...), 'x') }, "checksum mismatch"},
		{"no entry for this platform", func(r *release) { r.sums = []byte(sumLine("gemini-notebook-cli-other-amd64", []byte("other"))) }, "no checksum"},
		{"asset missing", func(r *release) { r.notFound = true }, "download failed"},
	}
	for _, ins := range installers(t) {
		for _, tt := range cases {
			t.Run(ins.name+"/"+tt.name, func(t *testing.T) {
				_, base := newRelease(t, ins.asset, cli, tt.prepare)
				dir := t.TempDir()
				target := filepath.Join(dir, ins.target)
				if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
					t.Fatal(err)
				}
				res := ins.run(t, environment(ins, t.TempDir(), "GEMINI_NOTEBOOK_CLI_BASE_URL="+base, "GEMINI_NOTEBOOK_CLI_INSTALL_DIR="+dir))
				if res.code == 0 {
					t.Fatalf("installed despite the failure: %s", res.output)
				}
				if !strings.Contains(strings.ToLower(res.output), tt.want) {
					t.Errorf("output does not say %q: %s", tt.want, res.output)
				}
				if string(readFile(t, target)) != "old" {
					t.Error("the existing install was modified")
				}
				if got := entries(t, dir); len(got) != 1 {
					t.Errorf("files were added to the install directory: %v", got)
				}
			})
		}
	}
}

func TestRejectsBadInputBeforeAnyRequest(t *testing.T) {
	t.Parallel()
	cli := readFile(t, cliBinary(t))
	cases := []struct {
		name string
		env  func(base string) []string
		want string
	}{
		{"version with shell characters", func(string) []string { return []string{"GEMINI_NOTEBOOK_CLI_VERSION=v1;touch x"} }, "invalid version"},
		{"version that is not a version", func(string) []string { return []string{"GEMINI_NOTEBOOK_CLI_VERSION=main"} }, "invalid version"},
		{"plain http to a remote host", func(string) []string { return []string{"GEMINI_NOTEBOOK_CLI_BASE_URL=http://example.org/releases"} }, "must be an https url"},
		{"a scheme that is not http", func(string) []string { return []string{"GEMINI_NOTEBOOK_CLI_BASE_URL=ftp://example.org"} }, "must be an https url"},
		// The real host of these is example.org: what precedes the @ is user information.
		{"loopback host with user information", func(string) []string {
			return []string{"GEMINI_NOTEBOOK_CLI_BASE_URL=http://localhost:80@example.org/releases"}
		}, "must be an https url"},
		{"loopback address with user information", func(string) []string {
			return []string{"GEMINI_NOTEBOOK_CLI_BASE_URL=http://127.0.0.1:80@example.org/releases"}
		}, "must be an https url"},
		{"user information on an https URL", func(string) []string {
			return []string{"GEMINI_NOTEBOOK_CLI_BASE_URL=https://user:secret@example.org/releases"}
		}, "must be an https url"},
		{"loopback with a port that is not a number", func(string) []string {
			return []string{"GEMINI_NOTEBOOK_CLI_BASE_URL=http://localhost:abc/releases"}
		}, "must be an https url"},
	}
	for _, ins := range installers(t) {
		for _, tt := range cases {
			t.Run(ins.name+"/"+tt.name, func(t *testing.T) {
				rel, base := newRelease(t, ins.asset, cli)
				dir := filepath.Join(t.TempDir(), "bin")
				env := environment(ins, t.TempDir(), "GEMINI_NOTEBOOK_CLI_BASE_URL="+base, "GEMINI_NOTEBOOK_CLI_INSTALL_DIR="+dir)
				env = append(env, tt.env(base)...) // a later entry wins
				res := ins.run(t, env)
				if res.code == 0 {
					t.Fatalf("accepted bad input: %s", res.output)
				}
				if !strings.Contains(strings.ToLower(res.output), tt.want) {
					t.Errorf("output does not say %q: %s", tt.want, res.output)
				}
				if len(rel.paths()) != 0 || len(entries(t, dir)) != 0 {
					t.Errorf("work started before the input was rejected: requests %v, files %v", rel.paths(), entries(t, dir))
				}
			})
		}
	}
}

// The shell script has command-line flags and a PATH hint; the PowerShell one
// is configured through the environment only.
func TestShellFlagsDefaultsAndPathHint(t *testing.T) {
	t.Parallel()
	cli := readFile(t, cliBinary(t))
	var ins *installer
	for _, candidate := range installers(t) {
		if candidate.shell {
			ins = &candidate
		}
	}
	if ins == nil {
		t.Skip("the shell installer does not run here")
	}

	t.Run("flags", func(t *testing.T) {
		rel, base := newRelease(t, ins.asset, cli)
		dir := filepath.Join(t.TempDir(), "flagged")
		res := ins.run(t, environment(*ins, t.TempDir(), "GEMINI_NOTEBOOK_CLI_BASE_URL="+base), "--dir", dir, "--version", "v0.1.0")
		if res.code != 0 || !slices.Contains(rel.paths(), "/download/v0.1.0/"+ins.asset) {
			t.Fatalf("exit %d, requests %v: %s", res.code, rel.paths(), res.output)
		}
		if _, err := os.Stat(filepath.Join(dir, binaryName)); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("default directory is under HOME", func(t *testing.T) {
		_, base := newRelease(t, ins.asset, cli)
		home := t.TempDir()
		res := ins.run(t, environment(*ins, home, "GEMINI_NOTEBOOK_CLI_BASE_URL="+base))
		if res.code != 0 {
			t.Fatalf("exit %d: %s", res.code, res.output)
		}
		if _, err := os.Stat(filepath.Join(home, ".local", "bin", binaryName)); err != nil {
			t.Fatalf("not installed under $HOME/.local/bin: %v\n%s", err, res.output)
		}
	})

	t.Run("path hint", func(t *testing.T) {
		_, base := newRelease(t, ins.asset, cli)
		dir := filepath.Join(t.TempDir(), "bin")
		off := ins.run(t, environment(*ins, t.TempDir(), "GEMINI_NOTEBOOK_CLI_BASE_URL="+base, "GEMINI_NOTEBOOK_CLI_INSTALL_DIR="+dir))
		if !strings.Contains(off.output, "export PATH=") {
			t.Errorf("no PATH hint although the directory is not on PATH: %s", off.output)
		}
		on := ins.run(t, environment(*ins, t.TempDir(), "GEMINI_NOTEBOOK_CLI_BASE_URL="+base, "GEMINI_NOTEBOOK_CLI_INSTALL_DIR="+dir, "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH")))
		if strings.Contains(on.output, "is not on your PATH") {
			t.Errorf("a PATH hint although the directory is on PATH: %s", on.output)
		}
	})

	t.Run("help and bad options", func(t *testing.T) {
		env := environment(*ins, t.TempDir())
		if help := ins.run(t, env, "--help"); help.code != 0 || !strings.Contains(help.output, "Usage:") {
			t.Errorf("--help: %+v", help)
		}
		for _, args := range [][]string{{"--nope"}, {"--version"}, {"--dir"}} {
			if res := ins.run(t, env, args...); res.code == 0 {
				t.Errorf("%v was accepted: %s", args, res.output)
			}
		}
	})

	// All work is inside main, called on the last line, so a download cut short
	// must install nothing and must not even start.
	t.Run("a truncated script does nothing", func(t *testing.T) {
		rel, base := newRelease(t, ins.asset, cli)
		full := string(readFile(t, "install.sh"))
		lastCall := strings.LastIndex(full, "main \"$@\"")
		if lastCall < 0 {
			t.Fatal("install.sh does not end with a call to main")
		}
		// The last line is a command in itself: a download that stops right after
		// "main" must not run it, or the flags that followed would be dropped.
		cuts := map[string]int{
			"before the call to main":  lastCall,
			"after the word main":      lastCall + len("main"),
			"before the closing brace": lastCall + len("main \"$@\""),
			"in the middle":            len(full) / 2,
		}
		for name, cut := range cuts {
			dir := filepath.Join(t.TempDir(), "bin")
			script := filepath.Join(t.TempDir(), "install.sh")
			if err := os.WriteFile(script, []byte(full[:cut]), 0o644); err != nil {
				t.Fatal(err)
			}
			sh, _ := exec.LookPath("sh")
			execute(t, environment(*ins, t.TempDir(), "GEMINI_NOTEBOOK_CLI_BASE_URL="+base, "GEMINI_NOTEBOOK_CLI_INSTALL_DIR="+dir), sh, script)
			if len(rel.paths()) != 0 || len(entries(t, dir)) != 0 {
				t.Errorf("cut %s: requests %v, files %v", name, rel.paths(), entries(t, dir))
			}
		}
	})
}
