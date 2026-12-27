package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"nofx/auth"
	"nofx/crypto"
	"nofx/store"
)

// cliTestEnv 生成 CLI 子进程所需的加密环境（RSA 密钥只生成一次）。
var cliTestEnv struct {
	once sync.Once
	env  map[string]string
	err  error
}

func cliSubprocessEnv(t *testing.T) map[string]string {
	t.Helper()
	cliTestEnv.once.Do(func() {
		privPEM, _, err := crypto.GenerateKeyPair()
		if err != nil {
			cliTestEnv.err = err
			return
		}
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			cliTestEnv.err = err
			return
		}
		cliTestEnv.env = map[string]string{
			"NOFX_CLI_HELPER":        "1",
			"JWT_SECRET":             strings.Repeat("t", 48),
			"DATA_ENCRYPTION_KEY":    base64.StdEncoding.EncodeToString(key),
			"RSA_PRIVATE_KEY":        strings.ReplaceAll(privPEM, "\n", `\n`),
			"EXPERIENCE_IMPROVEMENT": "false",
			"DB_TYPE":                "sqlite",
		}
	})
	if cliTestEnv.err != nil {
		t.Fatalf("准备 CLI 测试环境失败：%v", cliTestEnv.err)
	}
	env := make(map[string]string, len(cliTestEnv.env))
	for k, v := range cliTestEnv.env {
		env[k] = v
	}
	return env
}

// mergeEnv 用 override 覆盖（而不是重复追加）同名环境变量，避免宿主环境影响子进程。
func mergeEnv(base []string, override map[string]string) []string {
	out := make([]string, 0, len(base)+len(override))
	for _, kv := range base {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		if _, exists := override[key]; exists {
			continue
		}
		out = append(out, kv)
	}
	for k, v := range override {
		out = append(out, k+"="+v)
	}
	return out
}

// TestCLIHelperProcess 不是真正的测试：它作为子进程入口执行 runCLISubcommand，
// 使依赖 os.Exit 的 CLI 错误/成功路径可以在独立进程中验证。
func TestCLIHelperProcess(t *testing.T) {
	if os.Getenv("NOFX_CLI_HELPER") != "1" {
		return
	}
	raw := os.Getenv("NOFX_CLI_ARGS")
	var args []string
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &args); err != nil {
			os.Exit(3)
		}
	}
	runCLISubcommand(args)
	os.Exit(0)
}

// runCLI 在隔离的临时目录中以子进程方式执行 CLI 子命令，返回退出码与输出。
func runCLI(t *testing.T, stdin string, cliArgs ...string) (int, string, string) {
	t.Helper()
	env := cliSubprocessEnv(t)
	encoded, err := json.Marshal(cliArgs)
	if err != nil {
		t.Fatalf("编码 CLI 参数：%v", err)
	}
	env["NOFX_CLI_ARGS"] = string(encoded)

	cmd := exec.Command(os.Args[0], "-test.run=TestCLIHelperProcess")
	// 隔离 cwd：避免 godotenv.Load 读取仓库根目录的真实 .env。
	cmd.Dir = t.TempDir()
	cmd.Env = mergeEnv(os.Environ(), env)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			t.Fatalf("执行 CLI 子进程失败：%v", err)
		}
	}
	return code, stdout.String(), stderr.String()
}

func seedCLIUser(t *testing.T, dbPath, email, password string) {
	t.Helper()
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if err := st.User().Create(&store.User{ID: "cli-test-user", Email: email, PasswordHash: hash}); err != nil {
		t.Fatalf("create user: %v", err)
	}
}

func userCount(t *testing.T, dbPath string) int {
	t.Helper()
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	n, err := st.User().Count()
	if err != nil {
		t.Fatalf("User().Count: %v", err)
	}
	return n
}

func TestResolveNewPasswordFromFlag(t *testing.T) {
	got, err := resolveNewPassword("abcdefgh")
	if err != nil || got != "abcdefgh" {
		t.Fatalf("合法密码应原样返回：got=%q err=%v", got, err)
	}
	if _, err := resolveNewPassword("short"); err == nil {
		t.Fatal("过短密码应报错")
	}
}

func TestResolveNewPasswordFromStdin(t *testing.T) {
	withStdin := func(t *testing.T, input string) (string, error) {
		t.Helper()
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.WriteString(input); err != nil {
			t.Fatal(err)
		}
		_ = w.Close()
		old := os.Stdin
		os.Stdin = r
		t.Cleanup(func() {
			os.Stdin = old
			_ = r.Close()
		})
		return resolveNewPassword("")
	}

	t.Run("valid with newline", func(t *testing.T) {
		got, err := withStdin(t, "newpassword123\n")
		if err != nil || got != "newpassword123" {
			t.Fatalf("got=%q err=%v", got, err)
		}
	})
	t.Run("trims CRLF", func(t *testing.T) {
		got, err := withStdin(t, "newpassword123\r\n")
		if err != nil || got != "newpassword123" {
			t.Fatalf("got=%q err=%v", got, err)
		}
	})
	t.Run("empty rejected", func(t *testing.T) {
		if _, err := withStdin(t, "\n"); err == nil {
			t.Fatal("空输入应报错")
		}
	})
	t.Run("too short rejected", func(t *testing.T) {
		if _, err := withStdin(t, "short\n"); err == nil {
			t.Fatal("过短输入应报错")
		}
	})
}

func TestRunCLISubcommandDispatch(t *testing.T) {
	if runCLISubcommand(nil) {
		t.Fatal("空参数不应被识别为子命令")
	}
	if runCLISubcommand([]string{"unknown-command"}) {
		t.Fatal("未知子命令不应被识别")
	}
}

func TestResetPasswordHappyPath(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "cli.db")
	const email = "owner@example.com"
	seedCLIUser(t, dbPath, email, "old-password-123")

	code, stdout, stderr := runCLI(t, "",
		"reset-password", "--email", email, "--password", "new-password-456", "--db", dbPath)
	if code != 0 {
		t.Fatalf("reset-password 应成功退出，code=%d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "已重置") {
		t.Fatalf("stdout 缺少成功提示：%s", stdout)
	}

	st, err := store.New(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u, err := st.User().GetByEmail(email)
	if err != nil {
		t.Fatal(err)
	}
	if !auth.CheckPassword("new-password-456", u.PasswordHash) {
		t.Fatal("新密码应校验通过")
	}
	if auth.CheckPassword("old-password-123", u.PasswordHash) {
		t.Fatal("旧密码不应再校验通过")
	}
}

func TestResetPasswordFromStdin(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "cli.db")
	const email = "owner@example.com"
	seedCLIUser(t, dbPath, email, "old-password-123")

	code, _, stderr := runCLI(t, "stdin-password-789\n",
		"reset-password", "--email", email, "--db", dbPath)
	if code != 0 {
		t.Fatalf("stdin 输入密码应成功，code=%d stderr=%s", code, stderr)
	}
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u, err := st.User().GetByEmail(email)
	if err != nil {
		t.Fatal(err)
	}
	if !auth.CheckPassword("stdin-password-789", u.PasswordHash) {
		t.Fatal("stdin 提供的密码应生效")
	}
}

func TestResetPasswordErrors(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "cli.db")
	const email = "owner@example.com"
	seedCLIUser(t, dbPath, email, "old-password-123")

	t.Run("missing email exits 2", func(t *testing.T) {
		code, _, stderr := runCLI(t, "", "reset-password", "--db", dbPath)
		if code != 2 {
			t.Fatalf("缺少 --email 应以 2 退出，实际 %d", code)
		}
		if !strings.Contains(stderr, "--email") {
			t.Fatalf("stderr 应提示 --email：%s", stderr)
		}
	})

	t.Run("unknown email exits 1", func(t *testing.T) {
		code, _, stderr := runCLI(t, "",
			"reset-password", "--email", "nobody@example.com", "--password", "new-password-456", "--db", dbPath)
		if code != 1 {
			t.Fatalf("未知账户应以 1 退出，实际 %d", code)
		}
		if !strings.Contains(stderr, "未找到账户") {
			t.Fatalf("stderr 应提示未找到账户：%s", stderr)
		}
	})

	t.Run("short password rejected without changing stored hash", func(t *testing.T) {
		code, _, stderr := runCLI(t, "",
			"reset-password", "--email", email, "--password", "short", "--db", dbPath)
		if code != 1 {
			t.Fatalf("过短密码应以 1 退出，实际 %d", code)
		}
		if !strings.Contains(stderr, "至少") {
			t.Fatalf("stderr 应提示长度要求：%s", stderr)
		}
		st, err := store.New(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		u, err := st.User().GetByEmail(email)
		if err != nil {
			t.Fatal(err)
		}
		if !auth.CheckPassword("old-password-123", u.PasswordHash) {
			t.Fatal("被拒绝的重置不得修改密码")
		}
	})
}

func TestResetAccountRequiresTypedConfirmation(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "cli.db")
	seedCLIUser(t, dbPath, "owner@example.com", "old-password-123")

	// 输入非 wipe 的确认词：中止且数据不动。
	code, _, stderr := runCLI(t, "no\n", "reset-account", "--db", dbPath)
	if code != 1 {
		t.Fatalf("未确认应以 1 退出，实际 %d", code)
	}
	if !strings.Contains(stderr, "已中止") {
		t.Fatalf("stderr 应提示已中止：%s", stderr)
	}
	if n := userCount(t, dbPath); n != 1 {
		t.Fatalf("中止后用户数应仍为 1，实际 %d", n)
	}
}

func TestResetAccountWithYesWipesDatabase(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "cli.db")
	seedCLIUser(t, dbPath, "owner@example.com", "old-password-123")

	code, stdout, stderr := runCLI(t, "", "reset-account", "--yes", "--db", dbPath)
	if code != 0 {
		t.Fatalf("--yes 应成功退出，code=%d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "系统已清空") {
		t.Fatalf("stdout 缺少成功提示：%s", stdout)
	}
	if n := userCount(t, dbPath); n != 0 {
		t.Fatalf("reset-account 后用户数应为 0，实际 %d", n)
	}
}
