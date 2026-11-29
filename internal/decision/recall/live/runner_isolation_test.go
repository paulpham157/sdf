package live

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPiInstallArgvResolvesPrefixBin(t *testing.T) {
	realHome := t.TempDir()
	t.Setenv("HOME", realHome)
	t.Setenv("NPM_TOKEN", "npm-secret-token")
	prefix := t.TempDir()
	opt, piPath := prefixPiOpt(t, prefix)
	var piCalls int
	opt.execCmd = func(_ context.Context, name string, args []string, _ string, env []string) ([]byte, error) {
		if filepath.Base(name) != "pi" {
			return nil, nil
		}
		piCalls++
		if name != piPath {
			t.Errorf("pi argv0 %s, want %s", name, piPath)
		}
		blob := strings.Join(env, "\n")
		if !strings.Contains(blob, "NPM_CONFIG_IGNORE_SCRIPTS=true") {
			t.Errorf("ignore-scripts missing: %s", blob)
		}
		if envValue(env, "HOME") != piInstallHome(prefix) {
			t.Errorf("HOME %s", envValue(env, "HOME"))
		}
		if envValue(env, "NPM_CONFIG_PREFIX") != prefix {
			t.Errorf("NPM_CONFIG_PREFIX %s", envValue(env, "NPM_CONFIG_PREFIX"))
		}
		if strings.Contains(blob, "npm-secret-token") || strings.Contains(blob, realHome) {
			t.Errorf("env leaked: %s", blob)
		}
		if len(args) < 2 || args[0] != "install" || args[1] != "npm:pi-otel@0.3.0" {
			t.Errorf("args %v", args)
		}
		return nil, nil
	}
	if err := installCLI(context.Background(), piAgent{}, opt); err != nil {
		t.Fatal(err)
	}
	if piCalls != 1 {
		t.Fatalf("pi install calls %d", piCalls)
	}
}

func TestPiInstallFailureIsAWarning(t *testing.T) {
	t.Run("binary still usable", func(t *testing.T) {
		prefix := t.TempDir()
		binDir := filepath.Join(prefix, "bin")
		piPath := filepath.Join(binDir, "pi")
		npm := filepath.Join(t.TempDir(), "npm")
		if err := os.WriteFile(npm, []byte("npm\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		const key = "provider-key-value"
		opt := Options{
			Key:       key,
			Install:   true,
			cliPrefix: prefix,
			LookPath: func(name string) (string, error) {
				if name == "npm" {
					return npm, nil
				}
				return "", errors.New(name + " not on PATH")
			},
			execCmd: func(_ context.Context, name string, _ []string, _ string, _ []string) ([]byte, error) {
				if name == npm {
					if err := os.MkdirAll(binDir, 0o700); err != nil {
						return nil, err
					}
					if err := os.WriteFile(piPath, []byte("pi\n"), 0o755); err != nil {
						return nil, err
					}
					return nil, nil
				}
				if name != piPath {
					return []byte("wrong pi " + name), errors.New("wrong pi")
				}
				return []byte("could not fetch pi-otel " + key), errors.New("exit status 1")
			},
		}
		bin, ar, run := readyAgent(context.Background(), opt, piAgent{})
		if !run || bin != piPath || ar.Status != statusMeasured {
			t.Fatalf("run %v bin %s status %s reason %s", run, bin, ar.Status, ar.Reason)
		}
		if !strings.Contains(ar.Warning, "warning:") || !strings.Contains(ar.Warning, "pi-otel") {
			t.Fatal(ar.Warning)
		}
		if strings.Contains(ar.Warning, key) {
			t.Fatal(ar.Warning)
		}
		rep := Report{Agents: []AgentReport{ar}, Model: "m", K: 1}
		text := rep.Markdown()
		if !strings.Contains(text, "## Warnings") || !strings.Contains(text, "warning:") || !strings.Contains(text, "pi-otel") {
			t.Fatal(text)
		}
		body, err := rep.JSON()
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(body, `"warning"`) || strings.Contains(body, key) {
			t.Fatal(body)
		}
	})

	t.Run("missing binary keeps the error", func(t *testing.T) {
		prefix := t.TempDir()
		npm := filepath.Join(t.TempDir(), "npm")
		if err := os.WriteFile(npm, []byte("npm\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		opt := Options{
			Install:   true,
			cliPrefix: prefix,
			LookPath: func(name string) (string, error) {
				if name == "npm" {
					return npm, nil
				}
				return "", errors.New(name + " not on PATH")
			},
			execCmd: func(_ context.Context, name string, _ []string, _ string, _ []string) ([]byte, error) {
				if name == npm {
					return []byte("registry down"), errors.New("exit status 1")
				}
				return []byte("unexpected " + name), errors.New("unexpected")
			},
		}
		_, ar, run := readyAgent(context.Background(), opt, piAgent{})
		if run || ar.Status != statusUnavailable {
			t.Fatalf("run %v %+v", run, ar)
		}
		if !strings.Contains(ar.Reason, "Install failed:") || !strings.Contains(ar.Reason, "registry down") || !strings.Contains(ar.Reason, "exit status 1") {
			t.Fatal(ar.Reason)
		}
		text := Report{Agents: []AgentReport{ar}, Model: "m", K: 1}.Markdown()
		if !strings.Contains(text, "Install failed:") || !strings.Contains(text, "registry down") || !strings.Contains(text, "exit status 1") {
			t.Fatal(text)
		}
	})
}

func TestPiExtensionCopiedToRunHome(t *testing.T) {
	prefix := t.TempDir()
	opt, piPath := prefixPiOpt(t, prefix)
	opt.execCmd = func(_ context.Context, name string, _ []string, _ string, env []string) ([]byte, error) {
		if name != piPath {
			return nil, nil
		}
		dest := filepath.Join(envValue(env, "HOME"), ".pi", "agent", "npm", "node_modules", "pi-otel", "index.js")
		if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(dest, []byte("otel"), 0o600); err != nil {
			return nil, err
		}
		return nil, nil
	}
	if err := installCLI(context.Background(), piAgent{}, opt); err != nil {
		t.Fatal(err)
	}
	runHome := t.TempDir()
	if err := restorePiAgent(prefix, runHome); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(runHome, ".pi", "agent", "npm", "node_modules", "pi-otel", "index.js"))
	if err != nil || string(got) != "otel" {
		t.Fatalf("%v %q", err, got)
	}
}

func TestGitAndGoUseIsolatedHome(t *testing.T) {
	t.Run("preserves go caches", func(t *testing.T) {
		realHome := t.TempDir()
		t.Setenv("HOME", realHome)
		poison := filepath.Join(realHome, ".gitconfig")
		if err := os.WriteFile(poison, []byte("[credential]\n\thelper = poison\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("GIT_CONFIG_GLOBAL", poison)
		gocache := filepath.Join(realHome, "gocache")
		gomod := filepath.Join(realHome, "mod")
		gopath := filepath.Join(realHome, "gopath")
		t.Setenv("GOCACHE", gocache)
		t.Setenv("GOMODCACHE", gomod)
		t.Setenv("GOPATH", gopath)

		var homes []string
		var gitN, goN int
		opt := Options{
			Key: "provider-key-value",
			execCmd: func(_ context.Context, name string, args []string, _ string, env []string) ([]byte, error) {
				home := assertIsolatedToolEnv(t, name, realHome, poison, env)
				homes = append(homes, home)
				switch name {
				case "git":
					gitN++
				case "go":
					goN++
					if !containsString(args, "-buildvcs=false") {
						t.Errorf("go args %v", args)
					}
					if envValue(env, "GOCACHE") != gocache || envValue(env, "GOMODCACHE") != gomod || envValue(env, "GOPATH") != gopath {
						t.Errorf("caches GOCACHE=%s GOMODCACHE=%s GOPATH=%s", envValue(env, "GOCACHE"), envValue(env, "GOMODCACHE"), envValue(env, "GOPATH"))
					}
				default:
					t.Errorf("unexpected command %s", name)
				}
				return nil, nil
			},
		}
		if err := gitInit(context.Background(), opt, t.TempDir()); err != nil {
			t.Fatal(err)
		}
		bin, owned, err := resolveSDF(context.Background(), opt)
		if err != nil {
			t.Fatal(err)
		}
		if owned {
			t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(bin)) })
		}
		if gitN != 4 || goN != 1 {
			t.Fatalf("git %d go %d", gitN, goN)
		}
		assertHomesRemoved(t, homes)
	})

	t.Run("unset caches stay outside the temp home", func(t *testing.T) {
		realHome := t.TempDir()
		t.Setenv("HOME", realHome)
		t.Setenv("XDG_CACHE_HOME", filepath.Join(realHome, "xdg"))
		t.Setenv("GOCACHE", "")
		t.Setenv("GOMODCACHE", "")
		t.Setenv("GOPATH", "")
		poison := filepath.Join(realHome, ".gitconfig")
		if err := os.WriteFile(poison, []byte("poison\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("GIT_CONFIG_GLOBAL", poison)

		var homes []string
		var sawGo bool
		opt := Options{
			execCmd: func(_ context.Context, name string, _ []string, _ string, env []string) ([]byte, error) {
				home := assertIsolatedToolEnv(t, name, realHome, poison, env)
				homes = append(homes, home)
				if name != "go" {
					return nil, nil
				}
				sawGo = true
				wantPath := filepath.Join(realHome, "go")
				if envValue(env, "GOPATH") != wantPath {
					t.Errorf("GOPATH %s", envValue(env, "GOPATH"))
				}
				if envValue(env, "GOMODCACHE") != filepath.Join(wantPath, "pkg", "mod") {
					t.Errorf("GOMODCACHE %s", envValue(env, "GOMODCACHE"))
				}
				if envValue(env, "GOCACHE") != filepath.Join(realHome, "xdg", "go-build") {
					t.Errorf("GOCACHE %s", envValue(env, "GOCACHE"))
				}
				for _, cache := range []string{"GOPATH", "GOMODCACHE", "GOCACHE"} {
					if strings.HasPrefix(envValue(env, cache), home) {
						t.Errorf("%s %s is inside the temp home", cache, envValue(env, cache))
					}
				}
				return nil, nil
			},
		}
		bin, owned, err := resolveSDF(context.Background(), opt)
		if err != nil {
			t.Fatal(err)
		}
		if owned {
			t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(bin)) })
		}
		if !sawGo {
			t.Fatal("go was not run")
		}
		assertHomesRemoved(t, homes)
	})
}

func assertIsolatedToolEnv(t *testing.T, name, realHome, poison string, env []string) string {
	t.Helper()
	home := envValue(env, "HOME")
	if home == "" || home == realHome || strings.HasPrefix(home, realHome+string(os.PathSeparator)) {
		t.Fatalf("%s HOME %q is the real home", name, home)
	}
	if _, err := os.Stat(home); err != nil {
		t.Fatalf("%s home: %v", name, err)
	}
	if envValue(env, "GIT_CONFIG_NOSYSTEM") != "1" {
		t.Fatalf("%s GIT_CONFIG_NOSYSTEM %q", name, envValue(env, "GIT_CONFIG_NOSYSTEM"))
	}
	global := envValue(env, "GIT_CONFIG_GLOBAL")
	if global == "" || global == poison {
		t.Fatalf("%s GIT_CONFIG_GLOBAL %q", name, global)
	}
	body, err := os.ReadFile(global)
	if err != nil || len(bytes.TrimSpace(body)) != 0 || strings.Contains(string(body), "poison") {
		t.Fatalf("%s gitconfig %s: %v %q", name, global, err, body)
	}
	if !strings.HasPrefix(global, home+string(os.PathSeparator)) {
		t.Fatalf("%s gitconfig %s is not under %s", name, global, home)
	}
	if strings.Contains(strings.Join(env, "\n"), "provider-key-value") {
		t.Fatalf("%s leaked the provider key", name)
	}
	return home
}

func assertHomesRemoved(t *testing.T, homes []string) {
	t.Helper()
	seen := map[string]bool{}
	for _, home := range homes {
		if seen[home] {
			continue
		}
		seen[home] = true
		if _, err := os.Stat(home); !os.IsNotExist(err) {
			t.Errorf("home %s still present: %v", home, err)
		}
	}
	if len(seen) == 0 {
		t.Fatal("no tool homes")
	}
}

func prefixPiOpt(t *testing.T, prefix string) (Options, string) {
	t.Helper()
	binDir := filepath.Join(prefix, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	piPath := filepath.Join(binDir, "pi")
	if err := os.WriteFile(piPath, []byte("not executed\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	decoyDir := t.TempDir()
	decoy := filepath.Join(decoyDir, "pi")
	if err := os.WriteFile(decoy, []byte("decoy\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	npm := filepath.Join(decoyDir, "npm")
	if err := os.WriteFile(npm, []byte("npm\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	opt := Options{
		cliPrefix: prefix,
		LookPath: func(name string) (string, error) {
			switch name {
			case "npm":
				return npm, nil
			case "pi":
				// A pi on the parent PATH must lose to prefix/bin/pi.
				return decoy, nil
			default:
				return "", errors.New("not on PATH: " + name)
			}
		},
	}
	return opt, piPath
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func TestLookUsesPathWhenPrefixHasNoPi(t *testing.T) {
	prefix := t.TempDir()
	if err := os.MkdirAll(filepath.Join(prefix, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prefix, "bin", "npm"), []byte("n"), 0o755); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(t.TempDir(), "pi")
	if err := os.WriteFile(want, []byte("p"), 0o755); err != nil {
		t.Fatal(err)
	}
	opt := Options{
		cliPrefix: prefix,
		LookPath: func(name string) (string, error) {
			if name != "pi" {
				return "", errors.New(name)
			}
			return want, nil
		},
	}
	got, err := opt.look("pi")
	if err != nil || got != want {
		t.Fatalf("got %s err %v", got, err)
	}
}

func TestLookSkipsNonExecutablePrefixFile(t *testing.T) {
	prefix := t.TempDir()
	bin := filepath.Join(prefix, "bin", "pi")
	if err := os.MkdirAll(filepath.Dir(bin), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(t.TempDir(), "pi")
	if err := os.WriteFile(want, []byte("p"), 0o755); err != nil {
		t.Fatal(err)
	}
	opt := Options{cliPrefix: prefix, LookPath: func(string) (string, error) { return want, nil }}
	got, err := opt.look("pi")
	if err != nil || got != want {
		t.Fatalf("non-executable: got %s err %v", got, err)
	}
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err = opt.look("pi")
	if err != nil || got != bin {
		t.Fatalf("executable: got %s err %v", got, err)
	}
}

func TestInstallKeepsEarlierErrorWhenPiHomeFails(t *testing.T) {
	prefix := t.TempDir()
	if err := os.WriteFile(filepath.Join(prefix, "pi-home"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	npm := filepath.Join(t.TempDir(), "npm")
	if err := os.WriteFile(npm, []byte("n"), 0o755); err != nil {
		t.Fatal(err)
	}
	opt := Options{
		cliPrefix: prefix,
		LookPath: func(name string) (string, error) {
			if name == "npm" {
				return npm, nil
			}
			return "", errors.New("missing " + name)
		},
		execCmd: func(context.Context, string, []string, string, []string) ([]byte, error) {
			return []byte("npm broke"), errors.New("exit status 3")
		},
	}
	err := installCLI(context.Background(), piAgent{}, opt)
	if err == nil || !strings.Contains(err.Error(), "npm broke") || !strings.Contains(err.Error(), "exit status 3") || !strings.Contains(err.Error(), "pi-home") {
		t.Fatal(err)
	}
}

func TestCommandFailureKeepsStatus(t *testing.T) {
	err := commandFailure("pi", []byte("pi-otel missing"), errors.New("exit status 1"), "")
	if !strings.Contains(err.Error(), "pi:") || !strings.Contains(err.Error(), "pi-otel missing") || !strings.Contains(err.Error(), "exit status 1") {
		t.Fatal(err)
	}
	long := commandFailure("pi", []byte(strings.Repeat("x", 500)), errors.New("exit status 1"), "")
	if !strings.Contains(long.Error(), "exit status 1") {
		t.Fatal(long)
	}
}

func TestRunCommandNilEnvDoesNotInherit(t *testing.T) {
	t.Setenv("SDF_RECALL_INHERIT_SENTINEL", "should-not-pass")
	var saw []string
	out, err := runCommand(context.Background(), Options{
		execCmd: func(_ context.Context, name string, _ []string, _ string, env []string) ([]byte, error) {
			if env == nil {
				t.Fatal("nil env")
			}
			saw = append([]string(nil), env...)
			if name != "/bin/sh" {
				t.Fatalf("name %s", name)
			}
			return nil, nil
		},
	}, "/bin/sh", []string{"-c", "printf %s \"$SDF_RECALL_INHERIT_SENTINEL\""}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(saw) != 0 || len(out) != 0 {
		t.Fatalf("env %v out %q", saw, out)
	}
	out, err = runCommand(context.Background(), Options{}, "/bin/sh", []string{"-c", "printf %s \"$SDF_RECALL_INHERIT_SENTINEL\""}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "" {
		t.Fatalf("inherited %q", out)
	}
}

func TestBuildEnvStripsCredentials(t *testing.T) {
	t.Setenv("GOAUTH", "netrc:secret-token")
	t.Setenv("GOPROXY", "https://user:pass@proxy.example,https://alt.example|https://user:secret@pipe.example,direct")
	t.Setenv("HTTPS_PROXY", "http://user:pass@127.0.0.1:9")
	t.Setenv("https_proxy", "https://alice:bob@secure.example")
	t.Setenv("HTTP_PROXY", "http://user:pw@corp.example:8080")
	t.Setenv("http_proxy", "http://user:pw@10.0.0.1:3128")
	t.Setenv("ALL_PROXY", "user:pw@all.example:1080")
	t.Setenv("all_proxy", "http://alice:bob@socks.example:1080")
	home := t.TempDir()
	env := buildEnv("provider-key", home, filepath.Join(home, "gitconfig"))
	assertNoProxySecrets(t, env)
	if envValue(env, "GOAUTH") != "off" {
		t.Fatalf("GOAUTH %s", envValue(env, "GOAUTH"))
	}
	if envValue(env, "GOPROXY") != "https://proxy.example,https://alt.example|https://pipe.example,direct" {
		t.Fatalf("GOPROXY %s", envValue(env, "GOPROXY"))
	}
	if envValue(env, "HTTPS_PROXY") != "http://127.0.0.1:9" || envValue(env, "https_proxy") != "https://secure.example" {
		t.Fatalf("https %s %s", envValue(env, "HTTPS_PROXY"), envValue(env, "https_proxy"))
	}
	if envValue(env, "HTTP_PROXY") != "http://corp.example:8080" || envValue(env, "http_proxy") != "http://10.0.0.1:3128" {
		t.Fatalf("http %s %s", envValue(env, "HTTP_PROXY"), envValue(env, "http_proxy"))
	}
	if envValue(env, "ALL_PROXY") != "all.example:1080" || envValue(env, "all_proxy") != "http://socks.example:1080" {
		t.Fatalf("all %s %s", envValue(env, "ALL_PROXY"), envValue(env, "all_proxy"))
	}

	install := installEnv(true, home, t.TempDir())
	assertNoProxySecrets(t, install)
	if envValue(install, "HTTPS_PROXY") != "http://127.0.0.1:9" || envValue(install, "http_proxy") != "http://10.0.0.1:3128" {
		t.Fatalf("install proxies %s", install)
	}
	if envValue(install, "ALL_PROXY") != "all.example:1080" || envValue(install, "all_proxy") != "http://socks.example:1080" {
		t.Fatalf("install all %s %s", envValue(install, "ALL_PROXY"), envValue(install, "all_proxy"))
	}
}

func TestBuildEnvStripsGoEnvFileProxy(t *testing.T) {
	unsetEnv(t, "GOPROXY")
	unsetEnv(t, "GOAUTH")
	file := filepath.Join(t.TempDir(), "goenv")
	body := "GOAUTH=netrc:file-secret-token\nGOPROXY=https://user:file-secret-pw@from-file.example,direct\n"
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOENV", file)
	home := t.TempDir()
	env := buildEnv("", home, filepath.Join(home, "gitconfig"))
	assertNoProxySecrets(t, env)
	if envValue(env, "GOENV") != file {
		t.Fatalf("GOENV %s", envValue(env, "GOENV"))
	}
	if envValue(env, "GOAUTH") != "off" {
		t.Fatalf("GOAUTH %s", envValue(env, "GOAUTH"))
	}
	if envValue(env, "GOPROXY") != "https://from-file.example,direct" {
		t.Fatalf("GOPROXY %s", envValue(env, "GOPROXY"))
	}
	if strings.Contains(strings.Join(env, "\n"), home+"/.config") {
		t.Fatal("GOENV resolved under the temp home")
	}
}

func TestSanitizeGOPROXY(t *testing.T) {
	got := sanitizeGOPROXY("https://user:pass@proxy.example,https://alt.example|https://user:secret@pipe.example,direct")
	if got != "https://proxy.example,https://alt.example|https://pipe.example,direct" {
		t.Fatal(got)
	}
	if sanitizeGOPROXY("off") != "off" || sanitizeGOPROXY("direct") != "direct" {
		t.Fatal(sanitizeGOPROXY("off"))
	}
	if stripURLUserinfo("not a url user:pass@host", "http") != "" {
		t.Fatal("unparsed credentials kept")
	}
	if stripURLUserinfo("user:pass@host:3128", "http") != "host:3128" {
		t.Fatal(stripURLUserinfo("user:pass@host:3128", "http"))
	}
	if stripURLUserinfo("user:pass@proxy.example", "https") != "https://proxy.example" {
		t.Fatal(stripURLUserinfo("user:pass@proxy.example", "https"))
	}
	if got := sanitizeGOPROXY("user:secret@proxy.example,direct"); got != "https://proxy.example,direct" {
		t.Fatal(got)
	}
}

func TestEffectiveGoProxyDefaultsWhenGoEnvFails(t *testing.T) {
	unsetEnv(t, "GOPROXY")
	t.Setenv("GOENV", "off")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	if got := effectiveGoProxy(""); got != defaultGoProxy {
		t.Fatalf("got %q", got)
	}
}

func TestEffectiveGoProxyDefaultsWhenGoEnvTimesOut(t *testing.T) {
	unsetEnv(t, "GOPROXY")
	t.Setenv("GOENV", "off")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go"), []byte("#!/bin/sh\nexec /bin/sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	prev := goEnvTimeout
	goEnvTimeout = 200 * time.Millisecond
	t.Cleanup(func() { goEnvTimeout = prev })
	if got := effectiveGoProxy(""); got != defaultGoProxy {
		t.Fatalf("got %q", got)
	}
}

func TestGoEnvValueUsesAllowlist(t *testing.T) {
	unsetEnv(t, "GOPROXY")
	t.Setenv("GOENV", "off")
	t.Setenv("GOAUTH", "netrc:secret-token")
	t.Setenv("NPM_TOKEN", "npm-secret-value")
	dir := t.TempDir()
	dump := filepath.Join(dir, "env.txt")
	script := "#!/bin/sh\n/usr/bin/env > '" + dump + "'\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "go"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	if got := effectiveGoProxy("provider-key"); got != defaultGoProxy {
		t.Fatalf("got %q", got)
	}
	body, err := os.ReadFile(dump)
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	if strings.Contains(text, "secret-token") || strings.Contains(text, "npm-secret-value") || strings.Contains(text, "provider-key") {
		t.Fatalf("parent secret in go env:\n%s", text)
	}
	if !strings.Contains(text, "HOME=") || !strings.Contains(text, "PATH=") {
		t.Fatalf("allowlist missing:\n%s", text)
	}
}

func assertNoProxySecrets(t *testing.T, env []string) {
	t.Helper()
	blob := strings.Join(env, "\n")
	for _, secret := range []string{"user:pass", "user:secret", "user:pw", "alice:bob", "secret-token", "file-secret-pw", "netrc:file-secret"} {
		if strings.Contains(blob, secret) {
			t.Fatalf("secret %s in %s", secret, blob)
		}
	}
}

func unsetEnv(t *testing.T, key string) {
	t.Helper()
	val, ok := os.LookupEnv(key)
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if ok {
			os.Setenv(key, val)
		} else {
			os.Unsetenv(key)
		}
	})
}
