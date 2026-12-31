package storagecheck

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	root       = "../.."
	cliVersion = "2.2.1"
)

// signerProgram runs the signer of the generated service. The test writes it
// into the temporary project only.
const signerProgram = `package main

import (
	"fmt"
	"os"

	"app/extensions/storage"
)

func main() {
	token, err := storage.CreateToken(storage.Caller{Subject: os.Args[1], TenantID: os.Args[2]})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Print(token)
}
`

// TestStorage generates, builds and starts real services with the Apso CLI.
// It needs Go, Node.js and network access to npm and the Go proxy.
// Set APSO_CLI_BIN to test a CLI that is not published.
func TestStorage(t *testing.T) {
	skipOutsideTemplate(t)

	ctx := context.Background()
	if deadline, ok := t.Deadline(); ok {
		// Stop the commands before the test limit, so that the cleanup runs.
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline.Add(-20*time.Second))
		t.Cleanup(cancel)
	}

	key, privatePEM := newSigningKey(t)
	deployment := []string{
		"SERVICE_ID=10",
		"APSO_SERVICE_ID=stack-abc123",
		"APSO_ENVIRONMENT=staging",
	}
	withKey := append(slices.Clone(deployment), "APSO_STORAGE_SIGNING_KEY="+privatePEM)

	database := installDatabase(t, ctx)
	stored := newProject(t, ctx, map[string]any{
		"buckets": []any{map[string]any{"name": "documents", "public": false, "versioning": true}},
	})
	plain := newProject(t, ctx, nil)

	files := map[string][]byte{downloadPath("tenant-a"): []byte("test")}
	stub := newStorageStub(t, &key.PublicKey, time.Now, files)

	t.Run("[16.1] Generate and start a service with a declared storage bucket", func(t *testing.T) {
		stored.ensureBuilt(t)
		stored.checkHealth(t, database, withKey)
	})

	t.Run("[16.2] Generate and start a service without a storage declaration", func(t *testing.T) {
		plain.ensureBuilt(t)
		plain.checkHealth(t, database, deployment)
		if _, found := readSchema(t, plain.dir)["storage"]; found {
			t.Error(".apsorc has the key \"storage\"")
		}
	})

	t.Run("[16.3] Read an authorized file with a token from the generated service", func(t *testing.T) {
		token := stored.sign(t, withKey, "u1", "tenant-a")
		status, body := download(t, stub.URL, "tenant-a", token)
		if status != http.StatusOK || string(body) != "test" {
			t.Errorf("got status %d and body %q, want 200 and \"test\"", status, body)
		}
	})

	t.Run("[16.4] Refuse a token of another tenant", func(t *testing.T) {
		token := stored.sign(t, withKey, "u2", "tenant-b")
		status, body := download(t, stub.URL, "tenant-a", token)
		checkRefusal(t, status, body, http.StatusNotFound, "Storage target not found")
	})

	t.Run("[16.5] Refuse an expired token", func(t *testing.T) {
		token := stored.sign(t, withKey, "u1", "tenant-a")
		claims := jwt.MapClaims{}
		if _, _, err := jwt.NewParser().ParseUnverified(token, claims); err != nil {
			t.Fatal("the signer did not print a token")
		}
		issued, err := claims.GetIssuedAt()
		if err != nil || issued == nil {
			t.Fatal("the token has no valid iat claim")
		}
		at := func(seconds int) *time.Time {
			clock := issued.Add(time.Duration(seconds) * time.Second)
			return &clock
		}
		clock := at(299)
		timed := newStorageStub(t, &key.PublicKey, func() time.Time { return *clock }, files)
		// The same token is valid before it expires, so only the clock causes the refusal.
		if status, _ := download(t, timed.URL, "tenant-a", token); status != http.StatusOK {
			t.Errorf("got status %d at 299 seconds, want 200", status)
		}
		clock = at(301)
		status, body := download(t, timed.URL, "tenant-a", token)
		checkRefusal(t, status, body, http.StatusUnauthorized, "Authentication required")
	})

	t.Run("[16.6] Keep provider keys and the signing key out of the generated files", func(t *testing.T) {
		stored.ensureBuilt(t)
		accessKey, secretKey := randomText(t), randomText(t)
		_, uniquePEM := newSigningKey(t)
		env := append(slices.Clone(deployment),
			"R2_ACCESS_KEY_ID="+accessKey,
			"R2_SECRET_ACCESS_KEY="+secretKey,
			"APSO_STORAGE_SIGNING_KEY="+uniquePEM)
		if err := stored.build(env); err != nil {
			t.Fatal(err)
		}
		checkNoSecrets(t, stored, accessKey, secretKey, uniquePEM)
	})

	t.Run("[16.7] Keep the storage declaration and the signer after a second generation and build", func(t *testing.T) {
		stored.ensureBuilt(t)
		newField := regexp.MustCompile(`(?m)^\s*Body\s.*json:"body`)
		if newField.Match(stored.read(t, "autogen/models/note.go")) {
			t.Fatal("the model has the field \"body\" before the schema change")
		}
		schema := readSchema(t, stored.dir)
		schema["entities"] = []any{note("title", "body")}
		writeSchema(t, stored.dir, schema)
		kept := []string{".apsorc", "extensions/storage/token.go"}
		before := map[string][]byte{}
		for _, name := range kept {
			before[name] = stored.read(t, name)
		}

		if err := stored.build(nil); err != nil {
			t.Fatal(err)
		}
		if !newField.Match(stored.read(t, "autogen/models/note.go")) {
			t.Error("autogen/models/note.go does not contain the new field \"body\"")
		}
		for _, name := range kept {
			if !bytes.Equal(before[name], stored.read(t, name)) {
				t.Errorf("the second generation changed %s", name)
			}
		}
		stored.checkHealth(t, database, withKey)
		token := stored.sign(t, withKey, "u1", "tenant-a")
		if status, _ := download(t, stub.URL, "tenant-a", token); status != http.StatusOK {
			t.Errorf("got status %d, want 200", status)
		}
	})

	t.Run("[16.8] Record the tested versions", func(t *testing.T) {
		stored.ensureBuilt(t)
		recorded := testedVersions(t)
		check := func(name, want string) {
			if recorded[name] != want {
				t.Errorf("README.md records %q for %s, want %q", recorded[name], name, want)
			}
		}
		module := readRoot(t, "go.mod")
		check("Go", firstMatch(t, module, `(?m)^go (\S+)$`))
		check("Gin", firstMatch(t, module, `github\.com/gin-gonic/gin (v\S+)`))
		check("`golang-jwt/jwt`", firstMatch(t, module, `github\.com/golang-jwt/jwt/v5 (v\S+)`))
		check("Server contract commit", "`"+serverCommit+"`")

		if os.Getenv("APSO_CLI_BIN") != "" {
			t.Log("APSO_CLI_BIN is set, so the CLI version is not compared")
			return
		}
		var lock struct {
			CLIVersion string `json:"cliVersion"`
		}
		if err := json.Unmarshal(stored.read(t, ".apso/autogen.lock"), &lock); err != nil {
			t.Fatal(err)
		}
		check("`@apso/cli`", lock.CLIVersion)
	})
}

// skipOutsideTemplate skips this slow test in a project made from the template.
func skipOutsideTemplate(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		t.Skip("this directory is not a Git checkout of the template")
	}
	schema := readSchema(t, root)
	if entities, _ := schema["entities"].([]any); len(entities) > 0 {
		t.Skip(".apsorc has an entity, so this is not the template")
	}
	for _, name := range []string{"serviceId", "serviceName"} {
		if _, found := schema[name]; found {
			t.Skipf(".apsorc has a %s, so this is not the template", name)
		}
	}
}

// project is a temporary copy of the template with the entity Note.
type project struct {
	ctx    context.Context
	dir    string
	binary string
	built  bool
	err    error
}

func newProject(t *testing.T, ctx context.Context, storage map[string]any) *project {
	t.Helper()
	p := &project{ctx: ctx, dir: t.TempDir(), binary: filepath.Join(t.TempDir(), "service")}
	list := exec.CommandContext(ctx, "git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	list.Dir = root
	names, err := list.Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	for _, name := range strings.Split(strings.Trim(string(names), "\x00"), "\x00") {
		content, err := os.ReadFile(filepath.Join(root, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue // deleted in the checkout, but still in the index
		}
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(p.dir, name), content)
	}

	schema := readSchema(t, p.dir)
	schema["entities"] = []any{note("title")}
	if storage != nil {
		schema["storage"] = storage
	}
	writeSchema(t, p.dir, schema)
	writeFile(t, filepath.Join(p.dir, "cmd", "storagetoken", "main.go"), []byte(signerProgram))
	return p
}

func note(fields ...string) map[string]any {
	list := []any{}
	for _, name := range fields {
		list = append(list, map[string]any{"name": name, "type": "text", "nullable": true})
	}
	return map[string]any{"name": "Note", "created_at": true, "updated_at": true, "fields": list}
}

// ensureBuilt builds the project once, so that each scenario can also run alone.
func (p *project) ensureBuilt(t *testing.T) {
	t.Helper()
	if !p.built {
		p.built = true
		p.err = p.build(nil)
	}
	if p.err != nil {
		t.Fatal(p.err)
	}
}

// build runs the commands that a developer runs after a schema change.
func (p *project) build(env []string) error {
	cli := []string{"npx", "-y", "@apso/cli@" + cliVersion}
	if custom := strings.Fields(os.Getenv("APSO_CLI_BIN")); len(custom) > 0 {
		cli = custom
	}
	if err := run(p.ctx, p.dir, append(slices.Clone(env), "APSO_INTERNAL=1"), append(cli, "generate")...); err != nil {
		return err
	}
	// One dropped connection to proxy.golang.org fails a bare go mod tidy.
	for attempt := 1; ; attempt++ {
		err := run(p.ctx, p.dir, env, "go", "mod", "tidy")
		if err == nil {
			break
		}
		if attempt == 3 {
			return err
		}
		time.Sleep(time.Duration(attempt) * 10 * time.Second)
	}
	if err := run(p.ctx, p.dir, env, "go", "run", "github.com/swaggo/swag/cmd/swag@v1.16.3", "init", "-g", "cmd/main.go", "-o", "docs"); err != nil {
		return err
	}
	return run(p.ctx, p.dir, env, "go", "build", "-o", p.binary, "./cmd")
}

func (p *project) read(t *testing.T, name string) []byte {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(p.dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return content
}

// sign returns a token from the signer of the generated service.
func (p *project) sign(t *testing.T, env []string, subject, tenant string) string {
	t.Helper()
	p.ensureBuilt(t)
	cmd := command(p.ctx, p.dir, env, "go", "run", "./cmd/storagetoken", subject, tenant)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("the signer failed: %v\n%s", err, stderr.String()) // stdout can hold a token
	}
	return stdout.String()
}

// checkHealth starts the built service with a new database and reads /health.
func (p *project) checkHealth(t *testing.T, database string, env []string) {
	t.Helper()
	databasePort := freePort(t)
	start(t, command(p.ctx, filepath.Dir(database), nil, database, "--port", databasePort), func() bool {
		conn, err := net.DialTimeout("tcp", "127.0.0.1:"+databasePort, time.Second)
		if err != nil {
			return false
		}
		return conn.Close() == nil
	})

	port := freePort(t)
	service := command(p.ctx, p.dir, append(slices.Clone(env),
		"DATABASE_URL=postgres://postgres:postgres@127.0.0.1:"+databasePort+"/postgres?sslmode=disable",
		"DATABASE_SYNC=true",
		"PORT="+port,
	), p.binary)
	client := http.Client{Timeout: 2 * time.Second}
	var status int
	var body []byte
	start(t, service, func() bool {
		response, err := client.Get("http://127.0.0.1:" + port + "/health")
		if err != nil {
			return false
		}
		defer response.Body.Close()
		status = response.StatusCode
		body, err = io.ReadAll(response.Body)
		return err == nil
	})
	var health struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(body, &health); err != nil || status != http.StatusOK || health.Status != "ok" {
		t.Errorf("GET /health returned status %d and body %q", status, body)
	}
}

// installDatabase installs the PGlite server of package.json and returns its path.
func installDatabase(t *testing.T, ctx context.Context) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "package.json"), []byte(readRoot(t, "package.json")))
	if err := run(ctx, dir, nil, "npm", "install", "--no-audit", "--no-fund"); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "node_modules", ".bin", "pglite-server")
}

// command prepares a command without the Apso, storage and database variables
// of the developer. Only env adds them.
func command(ctx context.Context, dir string, env []string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = dir
	cmd.WaitDelay = 5 * time.Second
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		// go test exports the GOROOT of its own toolchain. The CLI can select a
		// different go program, which does not compile with that GOROOT.
		inherited := name == "SERVICE_ID" || name == "PORT" || name == "GOROOT"
		for _, prefix := range []string{"APSO_", "R2_", "DATABASE_", "DB_", "OTEL_"} {
			inherited = inherited || strings.HasPrefix(name, prefix)
		}
		if !inherited {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, env...)
	return cmd
}

func run(ctx context.Context, dir string, env []string, args ...string) error {
	output, err := command(ctx, dir, env, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w\n%s", strings.Join(args, " "), err, output)
	}
	return nil
}

// start runs a server until the end of the test, and waits until ready is true.
func start(t *testing.T, cmd *exec.Cmd, ready func() bool) {
	t.Helper()
	name := filepath.Base(cmd.Path)
	log, err := os.Create(filepath.Join(t.TempDir(), "log"))
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-exited
		_ = log.Close()
	})
	fail := func(reason string) {
		output, _ := os.ReadFile(log.Name())
		t.Fatalf("%s %s\n%s", name, reason, output)
	}
	limit := time.After(60 * time.Second)
	for !ready() {
		select {
		case <-exited:
			fail("stopped before it was ready")
		case <-limit:
			fail("was not ready in 60 seconds")
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func freePort(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	return port
}

func download(t *testing.T, url, tenant, token string) (int, []byte) {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, url+downloadPath(tenant), nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "ApsoApplication "+token)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, body
}

func checkRefusal(t *testing.T, status int, body []byte, wantStatus int, wantMessage string) {
	t.Helper()
	var refusal struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &refusal); err != nil || status != wantStatus || refusal.Message != wantMessage {
		t.Errorf("got status %d and body %q, want %d and %q", status, body, wantStatus, wantMessage)
	}
}

// checkNoSecrets reads every file of the project except this test and its
// feature, which contain the variable names.
func checkNoSecrets(t *testing.T, p *project, accessKey, secretKey, privatePEM string) {
	t.Helper()
	values := map[string]string{"R2_ACCESS_KEY_ID": accessKey, "R2_SECRET_ACCESS_KEY": secretKey}
	// A file can hold the key with escaped newlines, so look for each line of it.
	for i, line := range strings.Split(strings.TrimSpace(privatePEM), "\n") {
		if !strings.HasPrefix(line, "-----") {
			values[fmt.Sprintf("APSO_STORAGE_SIGNING_KEY line %d", i)] = line
		}
	}
	checkValues := func(name string, content []byte) {
		for variable, value := range values {
			if bytes.Contains(content, []byte(value)) {
				t.Errorf("%s contains the value of %s", name, variable)
			}
		}
	}

	privateKey := regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY`)
	read := map[string]bool{}
	err := filepath.WalkDir(p.dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(p.dir, path)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(relative)
		if name == "internal/storagecheck" {
			return filepath.SkipDir
		}
		if entry.IsDir() || name == "features/16.feature" {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		top, _, _ := strings.Cut(name, "/")
		read[top] = true
		checkValues(name, content)
		for _, variable := range []string{"R2_ACCESS_KEY_ID", "R2_SECRET_ACCESS_KEY"} {
			if bytes.Contains(content, []byte(variable)) {
				t.Errorf("%s contains %s", name, variable)
			}
		}
		if privateKey.Match(content) {
			t.Errorf("%s contains a PEM private key", name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"autogen", "cmd", "docs", "extensions", ".apso", ".apsorc", ".env.example", "go.mod", "package.json", "Dockerfile", "docker-compose.yml"} {
		if !read[name] {
			t.Errorf("%s has no file to scan", name)
		}
	}
	binary, err := os.ReadFile(p.binary)
	if err != nil {
		t.Fatal(err)
	}
	checkValues("the built binary", binary)
}

// testedVersions returns the rows of the table "Tested versions" in README.md.
func testedVersions(t *testing.T) map[string]string {
	t.Helper()
	_, section, found := strings.Cut(readRoot(t, "README.md"), "\n### Tested versions\n")
	if !found {
		t.Fatal("README.md has no section \"Tested versions\"")
	}
	section, _, _ = strings.Cut(section, "\n#")
	rows := map[string]string{}
	for _, line := range strings.Split(section, "\n") {
		if cells := strings.Split(line, "|"); len(cells) == 4 {
			rows[strings.TrimSpace(cells[1])] = strings.TrimSpace(cells[2])
		}
	}
	return rows
}

func firstMatch(t *testing.T, text, pattern string) string {
	t.Helper()
	match := regexp.MustCompile(pattern).FindStringSubmatch(text)
	if match == nil {
		t.Fatalf("no match for %s", pattern)
	}
	return match[1]
}

func newSigningKey(t *testing.T) (*ecdsa.PrivateKey, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return key, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func randomText(t *testing.T) string {
	t.Helper()
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(value)
}

func readRoot(t *testing.T, name string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(root, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func readSchema(t *testing.T, dir string) map[string]any {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(dir, ".apsorc"))
	if err != nil {
		t.Fatal(err)
	}
	schema := map[string]any{}
	if err := json.Unmarshal(content, &schema); err != nil {
		t.Fatalf("parse .apsorc: %v", err)
	}
	return schema
}

func writeSchema(t *testing.T, dir string, schema map[string]any) {
	t.Helper()
	content, err := json.MarshalIndent(schema, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, ".apsorc"), append(content, '\n'))
}

func writeFile(t *testing.T, name string, content []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, content, 0o644); err != nil {
		t.Fatal(err)
	}
}
