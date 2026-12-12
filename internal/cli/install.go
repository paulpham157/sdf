package cli

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/paulpham157/sdf/internal/backup"
	"github.com/paulpham157/sdf/internal/sdfhome"
	"github.com/paulpham157/sdf/internal/setup"
)

func cmdInstall(args []string, stdout, stderr io.Writer) (code int) {
	for _, arg := range args {
		switch arg {
		case "--help", "-h":
			fmt.Fprintln(stdout, "usage: sdf install")
			fmt.Fprintln(stdout, "Create ~/.sdf/{bin,config,log,data}, copy this binary to ~/.sdf/bin/sdf,")
			fmt.Fprintln(stdout, "and migrate known artifacts from ~/.config/sdf. Does not start the daemon.")
			fmt.Fprintln(stdout, "Prints PATH guidance; does not edit shell rc files.")
			return 0
		default:
			unrecognizedArgs(stderr, arg)
			return 2
		}
	}
	home, err := sdfhome.UserHome()
	if err != nil {
		fmt.Fprintf(stderr, "sdf install: home directory: %s\n", err)
		return 1
	}
	run, err := beginBackup(append([]string{"install"}, args...))
	if err != nil {
		fmt.Fprintf(stderr, "sdf install: %s\n", displayErr(err))
		return 1
	}
	defer func() { code = closeBackup(run, "install", code, stdout, stderr) }()
	if err := sdfhome.EnsureLayout(home); err != nil {
		fmt.Fprintf(stderr, "sdf install: %s\n", displayErr(err))
		return 1
	}
	if err := sdfhome.MigrateLegacy(home, stdout); err != nil {
		fmt.Fprintf(stderr, "sdf install: migrate: %s\n", displayErr(err))
		return 1
	}
	if err := rewriteTemplateDir(home, run, stdout); err != nil {
		fmt.Fprintf(stderr, "sdf install: templateDir: %s\n", displayErr(err))
		return 1
	}
	dst, err := sdfhome.InstalledBinary(home)
	if err != nil {
		fmt.Fprintf(stderr, "sdf install: %s\n", err)
		return 1
	}
	src, err := os.Executable()
	if err != nil {
		fmt.Fprintf(stderr, "sdf install: cannot find this binary: %s\n", displayErr(err))
		return 1
	}
	src, err = filepath.EvalSymlinks(src)
	if err != nil {
		fmt.Fprintf(stderr, "sdf install: cannot resolve this binary: %s\n", displayErr(err))
		return 1
	}
	if err := copyBinary(src, dst); err != nil {
		fmt.Fprintf(stderr, "sdf install: copy binary: %s\n", displayErr(err))
		return 1
	}
	binDir, err := sdfhome.BinDir(home)
	if err != nil {
		fmt.Fprintf(stderr, "sdf install: %s\n", err)
		return 1
	}
	root, _ := sdfhome.Dir(home)
	fmt.Fprintf(stdout, "installed %s\n", dst)
	fmt.Fprintf(stdout, "SDF home is %s\n", root)
	fmt.Fprintf(stdout, "Add %s to PATH to run sdf from this install, for example:\n", binDir)
	fmt.Fprintf(stdout, "  export PATH=\"%s:$PATH\"\n", binDir)
	fmt.Fprintln(stdout, "sdf did not edit shell rc files.")
	fmt.Fprintln(stdout, "Daemon is not started. Run sdf start when ready.")
	return 0
}

func copyBinary(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Chmod(dst, 0o755)
}

func rewriteTemplateDir(home string, run *backup.Run, stdout io.Writer) error {
	legacy := sdfhome.LegacyGitTemplate(home)
	managed, err := sdfhome.ManagedGitTemplate(home)
	if err != nil {
		return err
	}
	cmd := exec.Command("git", "config", "--global", "--get", "init.templateDir")
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	cur := strings.TrimSpace(string(out))
	if cur == "" {
		return nil
	}
	sameLegacy, err := sameFilePath(cur, legacy)
	if err != nil || !sameLegacy {
		return nil
	}
	if err := setup.SetGlobalGitConfig(run, "init.templateDir", managed); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "updated init.templateDir %s -> %s\n", cur, managed)
	return nil
}

func sameFilePath(a, b string) (bool, error) {
	absA, err := filepath.Abs(a)
	if err != nil {
		return false, err
	}
	absB, err := filepath.Abs(b)
	if err != nil {
		return false, err
	}
	return absA == absB, nil
}
