package release_test

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows/registry"
)

const redirectedInstall = `
$ErrorActionPreference = 'Stop'
Add-Type -Namespace Test -Name Registry -MemberDefinition @'
[DllImport("advapi32.dll", CharSet = CharSet.Unicode)] public static extern int RegLoadAppKeyW(string file, out IntPtr key, int access, int options, int reserved);
[DllImport("advapi32.dll")] public static extern int RegOverridePredefKey(IntPtr key, IntPtr other);
'@
$private = [IntPtr]::Zero
if ([Test.Registry]::RegLoadAppKeyW($env:TEST_HIVE, [ref] $private, 0xF003F, 1, 0) -ne 0) { throw 'TEST: no private registry file' }
if ([Test.Registry]::RegOverridePredefKey([IntPtr] 0x80000001, $private) -ne 0) { throw 'TEST: the registry is not redirected' }
$currentUser = [Microsoft.Win32.Registry]::CurrentUser
if ($currentUser.GetSubKeyNames().Count -ne 0) { throw 'TEST: this is the real registry' }
if ($env:TEST_KIND) { $currentUser.CreateSubKey('Environment').SetValue('Path', $env:TEST_PATH, $env:TEST_KIND) }
if ($env:TEST_PROCESSOR) {
    function Get-ItemPropertyValue { $env:TEST_PROCESSOR }
}
$result = @{ Failure = ''; Path = ''; Kind = '' }
try { Invoke-RestMethod "$env:JOBBOARD_DOWNLOAD_URL/install.ps1" | Invoke-Expression } catch { $result.Failure = $_.Exception.Message }
$result.Session = $env:Path
$environment = $currentUser.OpenSubKey('Environment')
if ($environment -and $environment.GetValueNames() -contains 'Path') {
    $result.Path = [string] $environment.GetValue('Path', '', 'DoNotExpandEnvironmentNames')
    $result.Kind = [string] $environment.GetValueKind('Path')
}
[IO.File]::WriteAllText($env:TEST_RESULT, ($result | ConvertTo-Json))
`

type windowsInstall struct {
	t      *testing.T
	shell  string
	base   string
	folder string
	env    map[string]string
}

type windowsResult struct {
	Failure, Path, Kind, Session, output string
}

func eachPowerShell(t *testing.T, name string, test func(t *testing.T, shell string)) {
	t.Helper()
	for _, program := range []string{"powershell", "pwsh"} {
		t.Run(name+"/"+program, func(t *testing.T) {
			t.Parallel()
			shell, err := exec.LookPath(program)
			if err != nil {
				t.Skipf("%s is not installed", program)
			}
			test(t, shell)
		})
	}
}

func realPath(t *testing.T) string {
	t.Helper()
	key, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	path, _, err := key.GetStringValue("Path")
	if err := errors.Join(err, key.Close()); err != nil && !errors.Is(err, registry.ErrNotExist) {
		t.Fatal(err)
	}
	return path
}

func newWindowsInstall(t *testing.T, shell string, r *servedRelease) *windowsInstall {
	t.Helper()
	base := t.TempDir()
	w := &windowsInstall{t: t, shell: shell, base: base, folder: filepath.Join(base, "Local", "Programs", "jobboard")}
	w.env = map[string]string{
		"LOCALAPPDATA": filepath.Join(base, "Local"), "JOBBOARD_HOME": "", "JOBBOARD_DOWNLOAD_URL": r.url, "NO_PROXY": "127.0.0.1",
		"TEST_HIVE": filepath.Join(t.TempDir(), "private.hiv"), "TEST_RESULT": filepath.Join(t.TempDir(), "result.json"),
		"TEST_KIND": "ExpandString", "TEST_PATH": `%USERPROFILE%\go\bin;C:\tools`, "TEST_PROCESSOR": "",
	}
	for _, name := range []string{"USERPROFILE", "APPDATA", "TEMP", "TMP"} {
		w.env[name] = t.TempDir()
	}
	return w
}

func (w *windowsInstall) run() windowsResult {
	w.t.Helper()
	before := realPath(w.t)
	script := filepath.Join(w.t.TempDir(), "redirected.ps1")
	writeFile(w.t, script, redirectedInstall)
	cmd := exec.Command(w.shell, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script)
	cmd.Dir = w.base
	cmd.Env = slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(strings.ToUpper(entry), "=")
		_, replaced := w.env[name]
		return replaced || name == "PSMODULEPATH"
	})
	for name, value := range w.env {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		w.t.Fatalf("%v\n%s", err, out)
	}
	if realPath(w.t) != before {
		w.t.Fatal("the PATH of this user was changed")
	}
	result := windowsResult{output: strings.ReplaceAll(string(out), "\r\n", "\n")}
	if err := json.Unmarshal([]byte(readFile(w.t, w.env["TEST_RESULT"])), &result); err != nil {
		w.t.Fatal(err)
	}
	return result
}

func (w *windowsInstall) refused(want string) {
	w.t.Helper()
	before := tree(w.t, w.base)
	got := w.run()
	if !strings.HasPrefix(got.Failure, "nothing was installed: ") || !strings.Contains(got.Failure, want) || strings.Contains(got.output, nextStep) {
		w.t.Errorf("failure %q, want %q:\n%s", got.Failure, want, got.output)
	}
	if after := tree(w.t, w.base); !maps.Equal(before, after) || got.Path != w.env["TEST_PATH"] || got.Kind != w.env["TEST_KIND"] {
		w.t.Errorf("the refused install left %v and the PATH %q", after, got.Path)
	}
	if strings.Contains(got.Session, w.folder) {
		w.t.Error("the refused install changed the PATH of the session")
	}
}

func TestInstallPs1Installs(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		processor, arch, kind, path, wantKind, wantPath string
	}{
		"x64":              {"AMD64", "amd64", "ExpandString", `%USERPROFILE%\go\bin;C:\tools;`, "ExpandString", `%USERPROFILE%\go\bin;C:\tools;FOLDER`},
		"arm64":            {"ARM64", "arm64", "String", `C:\tools`, "String", `C:\tools;FOLDER`},
		"no PATH":          {"AMD64", "amd64", "", "", "ExpandString", "FOLDER"},
		"listed already":   {"AMD64", "amd64", "ExpandString", `%LOCALAPPDATA%\Programs\JobBoard\;C:\tools`, "ExpandString", `%LOCALAPPDATA%\Programs\JobBoard\;C:\tools`},
		"a similar folder": {"AMD64", "amd64", "String", `FOLDER2`, "String", `FOLDER2;FOLDER`},
	} {
		eachPowerShell(t, name, func(t *testing.T, shell string) {
			r := serveRelease(t)
			r.signWithAShortNumber()
			w := newWindowsInstall(t, shell, r)
			inFolder := func(text string) string { return strings.ReplaceAll(text, "FOLDER", w.folder) }
			w.env["TEST_PROCESSOR"], w.env["TEST_KIND"], w.env["TEST_PATH"] = tc.processor, tc.kind, inFolder(tc.path)
			got := w.run()
			program := filepath.Join(w.folder, "jobboard.exe")
			if got.Failure != "" || !strings.Contains(got.output, "Installed jobboard "+r.version+" as "+program+"\n") || !strings.HasSuffix(got.output, nextStep+"\n") {
				t.Fatalf("failure %q:\n%s", got.Failure, got.output)
			}
			if got.Path != inFolder(tc.wantPath) || got.Kind != tc.wantKind {
				t.Errorf("the PATH is %q (%s), want %q (%s)", got.Path, got.Kind, inFolder(tc.wantPath), tc.wantKind)
			}
			if strings.Contains(got.output, "to your PATH") != (tc.path != tc.wantPath) {
				t.Errorf("output:\n%s", got.output)
			}
			if !strings.HasSuffix(got.Session, ";"+w.folder) {
				t.Error("the program folder is not in the PATH of the session")
			}
			if files := tree(t, w.base); len(files) != 1 || files[program] != r.program("windows", tc.arch) {
				t.Errorf("%d files are left, want the program of the release only", len(files))
			}
		})
	}
}

func TestInstallPs1ReplacesARunningProgram(t *testing.T) {
	t.Parallel()
	eachPowerShell(t, "running", func(t *testing.T, shell string) {
		r := serveRelease(t)
		w := newWindowsInstall(t, shell, r)
		w.env["JOBBOARD_HOME"] = "portable"
		program := filepath.Join(w.base, "portable", "bin", "jobboard.exe")
		writeFile(t, program, readFile(t, filepath.Join(os.Getenv("SYSTEMROOT"), "System32", "PING.EXE")))
		running := exec.Command(program, "-n", "300", "127.0.0.1")
		if err := running.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() { _, _ = running.Process.Kill(), running.Wait() }()
		w.env["TEST_PROCESSOR"] = "AMD64"
		if got := w.run(); got.Failure != "" || !strings.HasSuffix(got.Path, ";"+filepath.Dir(program)) {
			t.Fatalf("failure %q, PATH %q", got.Failure, got.Path)
		}
		if readFile(t, program) != r.program("windows", "amd64") {
			t.Error("the program was not replaced")
		}
	})
}

func TestInstallPs1RefusesATamperedRelease(t *testing.T) {
	t.Parallel()
	for _, tt := range tamperings() {
		eachPowerShell(t, tt.name, func(t *testing.T, shell string) {
			r := serveRelease(t)
			archive := r.archive("windows", "amd64")
			tt.change(r, archive)
			w := newWindowsInstall(t, shell, r)
			w.env["TEST_PROCESSOR"] = "AMD64"
			writeFile(t, filepath.Join(w.folder, "jobboard.exe"), "old")
			w.refused(strings.ReplaceAll(tt.want, "ARCHIVE", archive))
		})
	}
}

func TestInstallPs1IsRefused(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ variable, value, want string }{
		"32-bit":          {"TEST_PROCESSOR", "x86", "no jobboard for the processor x86"},
		"no LOCALAPPDATA": {"LOCALAPPDATA", "", "LOCALAPPDATA is not set"},
	} {
		eachPowerShell(t, name, func(t *testing.T, shell string) {
			w := newWindowsInstall(t, shell, serveRelease(t))
			w.env[tc.variable] = tc.value
			w.refused(tc.want)
		})
	}
}

func TestInstallPs1SaysWhenThePathCannotBeChanged(t *testing.T) {
	t.Parallel()
	eachPowerShell(t, "PATH", func(t *testing.T, shell string) {
		w := newWindowsInstall(t, shell, serveRelease(t))
		w.env["TEST_KIND"], w.env["TEST_PATH"] = "DWord", "1"
		if got := w.run(); !strings.HasPrefix(got.Failure, "jobboard is installed, but "+w.folder+" cannot be added to your PATH") || got.Path != "1" {
			t.Errorf("failure %q, PATH %q", got.Failure, got.Path)
		}
	})
}
