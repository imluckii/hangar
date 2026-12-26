package auth

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/config"
)

func newMgr(t *testing.T, cfg *config.Config) *config.Manager {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	mgr, err := config.NewManager(path, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return mgr
}

func TestAdminAuthGate(t *testing.T) {
	handlerFor := func(mgr *config.Manager, sessions *SessionStore) http.Handler {
		return AdminAuth(mgr, sessions)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
	}

	// No password hash yet: first-run wizard state, group is open.
	mgr := newMgr(t, config.Default())
	rec := httptest.NewRecorder()
	handlerFor(mgr, NewSessionStore(0)).ServeHTTP(rec, httptest.NewRequest("GET", "/api/admin/version", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("first-run code = %d, want 200", rec.Code)
	}

	// With a hash set the group locks until a session cookie is presented.
	hash, err := HashPassword("hunter2")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Admin.PasswordHash = hash
	mgr2 := newMgr(t, cfg)
	sessions := NewSessionStore(time.Hour)

	rec2 := httptest.NewRecorder()
	handlerFor(mgr2, sessions).ServeHTTP(rec2, httptest.NewRequest("GET", "/api/admin/version", nil))
	if rec2.Code != http.StatusUnauthorized {
		t.Errorf("locked code = %d, want 401", rec2.Code)
	}

	token, err := sessions.Create()
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/api/admin/version", nil)
	req.AddCookie(&http.Cookie{Name: AdminSessionCookie, Value: token})
	rec3 := httptest.NewRecorder()
	handlerFor(mgr2, sessions).ServeHTTP(rec3, req)
	if rec3.Code != http.StatusOK {
		t.Errorf("session cookie code = %d, want 200", rec3.Code)
	}

	// Revoked (logged out) sessions stop working.
	sessions.Revoke(token)
	req2 := httptest.NewRequest("GET", "/api/admin/version", nil)
	req2.AddCookie(&http.Cookie{Name: AdminSessionCookie, Value: token})
	rec4 := httptest.NewRecorder()
	handlerFor(mgr2, sessions).ServeHTTP(rec4, req2)
	if rec4.Code != http.StatusUnauthorized {
		t.Errorf("revoked session code = %d, want 401", rec4.Code)
	}
}

func TestVerifyAdminPassword(t *testing.T) {
	hash, err := HashPassword("hunter2")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Admin.PasswordHash = hash
	if !VerifyAdminPassword(cfg, "hunter2") {
		t.Error("correct password refused")
	}
	if VerifyAdminPassword(cfg, "wrong") {
		t.Error("wrong password accepted")
	}
	if VerifyAdminPassword(config.Default(), "anything") {
		t.Error("unconfigured instance must refuse all passwords")
	}
}

// gatewayConfig builds a config locked behind gateway auth mode.
func gatewayConfig(t *testing.T, secret string) *config.Config {
	t.Helper()
	hash, err := HashPassword("hunter2")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Admin.PasswordHash = hash
	cfg.Admin.AuthMode = config.AuthModeGateway
	cfg.Admin.GatewaySecret = secret
	return cfg
}

func TestAdminAuthGatewayMode(t *testing.T) {
	const secret = "gw-" + "0123456789abcdef0123456789abcdef" // >= 16 chars
	handlerFor := func(mgr *config.Manager, sessions *SessionStore) http.Handler {
		return AdminAuth(mgr, sessions)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
	}

	cfg := gatewayConfig(t, secret)
	mgr := newMgr(t, cfg)
	sessions := NewSessionStore(time.Hour)
	handler := handlerFor(mgr, sessions)

	codeWith := func(prepare func(*http.Request)) int {
		req := httptest.NewRequest("GET", "/api/admin/version", nil)
		prepare(req)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Code
	}

	// Missing header: 401, same as any unauthenticated caller.
	if code := codeWith(func(*http.Request) {}); code != http.StatusUnauthorized {
		t.Errorf("no header code = %d, want 401", code)
	}
	// Wrong secret: still 401, no distinction.
	if code := codeWith(func(r *http.Request) { r.Header.Set(TrustHeader, "gw-wrong-wrong-wrong") }); code != http.StatusUnauthorized {
		t.Errorf("wrong secret code = %d, want 401", code)
	}
	// Correct header: through.
	if code := codeWith(func(r *http.Request) { r.Header.Set(TrustHeader, secret) }); code != http.StatusOK {
		t.Errorf("correct header code = %d, want 200", code)
	}
	// A still-valid session cookie keeps working in gateway mode.
	token, err := sessions.Create()
	if err != nil {
		t.Fatal(err)
	}
	if code := codeWith(func(r *http.Request) { r.AddCookie(&http.Cookie{Name: AdminSessionCookie, Value: token}) }); code != http.StatusOK {
		t.Errorf("session cookie in gateway mode code = %d, want 200", code)
	}
	// Cookie + header together: fine (either suffices).
	if code := codeWith(func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: AdminSessionCookie, Value: token})
		r.Header.Set(TrustHeader, secret)
	}); code != http.StatusOK {
		t.Errorf("cookie+header code = %d, want 200", code)
	}
}

func TestAdminAuthGatewayFirstRunStaysClosed(t *testing.T) {
	// Gateway mode hand-edited into config before any password exists: the
	// group must NOT fall into the open first-run state.
	cfg := config.Default()
	cfg.Admin.AuthMode = config.AuthModeGateway
	cfg.Admin.GatewaySecret = "gw-" + "0123456789abcdef0123456789abcdef"
	mgr := newMgr(t, cfg)
	handler := AdminAuth(mgr, NewSessionStore(0))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("GET", "/api/admin/version", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("first-run gateway code = %d, want 401", rec.Code)
	}
	rec2 := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/admin/version", nil)
	req.Header.Set(TrustHeader, cfg.Admin.GatewaySecret)
	handler.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusOK {
		t.Errorf("first-run gateway with header code = %d, want 200", rec2.Code)
	}
}

func TestGatewayTrusted(t *testing.T) {
	const secret = "gw-" + "0123456789abcdef0123456789abcdef"
	reqWithHeader := func(mode, configured, presented string) *http.Request {
		r := httptest.NewRequest("GET", "/", nil)
		if presented != "" {
			r.Header.Set(TrustHeader, presented)
		}
		return r
	}

	// Password mode: the header is ignored even when the secret matches.
	pw := config.Default()
	pw.Admin.AuthMode = config.AuthModePassword
	pw.Admin.GatewaySecret = secret
	if GatewayTrusted(pw, reqWithHeader("", secret, secret)) {
		t.Error("trust header accepted in password mode")
	}
	// Gateway mode with an empty configured secret trusts nothing.
	empty := config.Default()
	empty.Admin.AuthMode = config.AuthModeGateway
	if GatewayTrusted(empty, reqWithHeader("", "", "some-header-value")) {
		t.Error("empty configured secret trusted a header")
	}
	// Gateway mode: exact secret only.
	gw := gatewayConfig(t, secret)
	if !GatewayTrusted(gw, reqWithHeader("", secret, secret)) {
		t.Error("correct secret refused")
	}
	if GatewayTrusted(gw, reqWithHeader("", secret, secret+"x")) {
		t.Error("prefix secret accepted")
	}
	if GatewayTrusted(gw, reqWithHeader("", secret, "")) {
		t.Error("empty presented header accepted")
	}
	if GatewayTrusted(nil, reqWithHeader("", secret, secret)) {
		t.Error("nil config trusted")
	}
}

func TestGenerateGatewaySecret(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 16; i++ {
		secret, err := GenerateGatewaySecret()
		if err != nil {
			t.Fatal(err)
		}
		if len(secret) != 64 {
			t.Errorf("secret length = %d (%q)", len(secret), secret)
		}
		for _, r := range secret {
			if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
				t.Fatalf("secret not lowercase hex: %q", secret)
			}
		}
		if seen[secret] {
			t.Fatalf("duplicate secret generated: %q", secret)
		}
		seen[secret] = true
	}
}

func TestSessionStoreExpiry(t *testing.T) {
	s := NewSessionStore(50 * time.Millisecond)
	token, err := s.Create()
	if err != nil {
		t.Fatal(err)
	}
	if !s.Valid(token) {
		t.Fatal("fresh session invalid")
	}
	time.Sleep(70 * time.Millisecond)
	if s.Valid(token) {
		t.Error("expired session still valid")
	}
}

func TestGenerateKeyFormat(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 32; i++ {
		raw, hash, err := GenerateKey()
		if err != nil {
			t.Fatal(err)
		}
		if len(raw) != len("sk-hangar-")+48 {
			t.Errorf("key length = %d (%q)", len(raw), raw)
		}
		if raw[:10] != "sk-hangar-" {
			t.Errorf("key prefix missing: %q", raw)
		}
		if hash != HashKey(raw) || len(hash) != 64 {
			t.Errorf("hash mismatch: %q", hash)
		}
		if seen[raw] {
			t.Fatalf("duplicate key generated: %q", raw)
		}
		seen[raw] = true
	}
}

func keyConfig(t *testing.T, keys ...config.APIKey) *config.Config {
	t.Helper()
	cfg := config.Default()
	cfg.Accounts = []config.Account{{ID: "main", Provider: "codex", AuthFile: "data/codex-main.json"}}
	cfg.APIKeys = keys
	return cfg
}

func TestKeyStoreAuthenticate(t *testing.T) {
	good, goodHash, _ := GenerateKey()
	off, offHash, _ := GenerateKey()
	mgr := newMgr(t, keyConfig(t,
		config.APIKey{Name: "fleet", KeyHash: goodHash, Accounts: []string{"main"}},
		config.APIKey{Name: "off", KeyHash: offHash, Disabled: true},
	))
	ks := NewKeyStore(mgr, nil)

	if k, ok := ks.Authenticate(good); !ok || k.Name != "fleet" {
		t.Errorf("good key: ok=%v key=%+v", ok, k)
	}
	if _, ok := ks.Authenticate(off); ok {
		t.Error("disabled key accepted")
	}
	if _, ok := ks.Authenticate("sk-hangar-notarealkey"); ok {
		t.Error("unknown key accepted")
	}
	if _, ok := ks.Authenticate(""); ok {
		t.Error("empty token accepted")
	}
}

func TestKeyStoreRateLimit(t *testing.T) {
	_, hash, _ := GenerateKey()
	key := config.APIKey{Name: "busy", KeyHash: hash, RPM: 3}
	ks := NewKeyStore(newMgr(t, keyConfig(t, key)), nil)

	for i := 0; i < 3; i++ {
		if !ks.Allow(key) {
			t.Fatalf("request %d refused under the limit", i+1)
		}
	}
	if ks.Allow(key) {
		t.Error("4th request in a minute accepted with rpm=3")
	}
	// Unlimited keys never trip.
	_, hash2, _ := GenerateKey()
	free := config.APIKey{Name: "free", KeyHash: hash2}
	for i := 0; i < 100; i++ {
		if !ks.Allow(free) {
			t.Fatal("unlimited key refused")
		}
	}
}

// A key's last use is the key store's state, not the config's: a use and its
// flush leave config.yaml exactly as it was (same bytes, inode and mtime, no
// backup written) while the stamp lands in key-state.json and is read back
// from there after a restart.
func TestKeyStoreLastUsedNeverTouchesTheConfig(t *testing.T) {
	raw, hash, _ := GenerateKey()
	mgr := newMgr(t, keyConfig(t, config.APIKey{Name: "fleet", KeyHash: hash}))
	statePath := filepath.Join(t.TempDir(), "data", KeyStateFile)
	ks := NewKeyStoreWithState(mgr, nil, statePath)

	before, err := os.ReadFile(mgr.Path())
	if err != nil {
		t.Fatal(err)
	}
	stat, err := os.Stat(mgr.Path())
	if err != nil {
		t.Fatal(err)
	}

	key, ok := ks.Authenticate(raw)
	if !ok {
		t.Fatal("key rejected")
	}
	if !ks.Allow(key) {
		t.Fatal("allow refused")
	}
	used := ks.LastUsed("fleet")
	if used.IsZero() {
		t.Fatal("Allow did not record the use")
	}
	if !ks.LastUsed("never-used").IsZero() {
		t.Error("a key that never passed Allow has a last_used stamp")
	}
	if err := ks.FlushNow(); err != nil {
		t.Fatal(err)
	}

	after, err := os.ReadFile(mgr.Path())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("a last_used flush rewrote config.yaml:\n--- before ---\n%s\n--- after ---\n%s", before, after)
	}
	if bytes.Contains(after, []byte("last_used")) {
		t.Error("config.yaml carries a last_used line")
	}
	stat2, err := os.Stat(mgr.Path())
	if err != nil {
		t.Fatal(err)
	}
	// os.SameFile compares inode and device: a temp-and-rename rewrite
	// would be a different file.
	if !os.SameFile(stat, stat2) || stat.ModTime() != stat2.ModTime() {
		t.Errorf("config.yaml was rewritten: mtime %v -> %v (same inode: %v)",
			stat.ModTime(), stat2.ModTime(), os.SameFile(stat, stat2))
	}
	if _, err := os.Stat(mgr.Path() + ".bak"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a last_used flush wrote config.yaml.bak: %v", err)
	}

	// The stamp is in the state file, readable by whoever runs the service.
	written, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(written, []byte(`"fleet"`)) || bytes.Contains(written, []byte(hash)) {
		t.Errorf("state file = %s, want fleet's stamp and no key material", written)
	}
	if info, err := os.Stat(statePath); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("state file mode = %v (%v), want 0600", info.Mode().Perm(), err)
	}

	// Nothing new to flush: the state file is left alone too.
	stateStat, err := os.Stat(statePath)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	if err := ks.FlushNow(); err != nil {
		t.Fatal(err)
	}
	if stateStat2, err := os.Stat(statePath); err != nil || stateStat.ModTime() != stateStat2.ModTime() {
		t.Error("a flush with nothing to write touched the state file")
	}

	// A restart reads the stamp back from the state file.
	again := NewKeyStoreWithState(mgr, nil, statePath)
	if got := again.LastUsed("fleet"); !got.Equal(used) {
		t.Errorf("last_used after restart = %v, want %v", got, used)
	}
	if !again.LastUsed("never-used").IsZero() {
		t.Error("restart invented a stamp for a key that was never used")
	}
}

// A stamp dies with its key: a key removed from the config loses its entry
// on the next flush, and one minted afresh under a used name (Forget) never
// shows the old key's last use.
func TestKeyStoreForgetsRetiredKeys(t *testing.T) {
	_, aHash, _ := GenerateKey()
	_, bHash, _ := GenerateKey()
	mgr := newMgr(t, keyConfig(t,
		config.APIKey{Name: "a", KeyHash: aHash},
		config.APIKey{Name: "b", KeyHash: bHash},
	))
	statePath := filepath.Join(t.TempDir(), "data", KeyStateFile)
	ks := NewKeyStoreWithState(mgr, nil, statePath)
	for _, k := range mgr.Current().APIKeys {
		if !ks.Allow(k) {
			t.Fatal("allow refused")
		}
	}
	if err := ks.FlushNow(); err != nil {
		t.Fatal(err)
	}

	// b leaves the config the way the panel removes it.
	if _, err := mgr.Edit(func(c *config.Config) {
		c.APIKeys = c.APIKeys[:1]
	}); err != nil {
		t.Fatal(err)
	}
	if err := ks.FlushNow(); err != nil {
		t.Fatal(err)
	}
	if !ks.LastUsed("b").IsZero() {
		t.Error("a removed key kept its last_used stamp")
	}
	written, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(written, []byte(`"b"`)) || !bytes.Contains(written, []byte(`"a"`)) {
		t.Errorf("state file after the key left = %s, want only a", written)
	}

	// Forget clears a name at once, in memory and then on disk.
	ks.Forget("a")
	if !ks.LastUsed("a").IsZero() {
		t.Error("Forget left the stamp in memory")
	}
	if err := ks.FlushNow(); err != nil {
		t.Fatal(err)
	}
	if written, _ = os.ReadFile(statePath); bytes.Contains(written, []byte(`"a"`)) {
		t.Errorf("Forget left the stamp on disk: %s", written)
	}
}

// The state file is display state: an unreadable one is logged and starts
// clean, and entries for keys the config no longer holds are not loaded.
func TestKeyStoreStateNeverBlocksABoot(t *testing.T) {
	_, aHash, _ := GenerateKey()
	mgr := newMgr(t, keyConfig(t, config.APIKey{Name: "a", KeyHash: aHash}))
	statePath := filepath.Join(t.TempDir(), "data", KeyStateFile)
	if err := os.MkdirAll(filepath.Dir(statePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	var logs bytes.Buffer
	ks := NewKeyStoreWithState(mgr, slog.New(slog.NewTextHandler(&logs, nil)), statePath)
	if !ks.LastUsed("a").IsZero() {
		t.Error("a corrupt state file produced a stamp")
	}
	if !strings.Contains(logs.String(), "api key state unreadable") {
		t.Errorf("a corrupt state file was not logged: %q", logs.String())
	}

	// A valid file naming keys that are gone loads nothing for them.
	old := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	raw, err := json.Marshal(keyState{LastUsed: map[string]time.Time{"retired": old}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	logs.Reset()
	ks = NewKeyStoreWithState(mgr, slog.New(slog.NewTextHandler(&logs, nil)), statePath)
	if !ks.LastUsed("retired").IsZero() || !ks.LastUsed("a").IsZero() {
		t.Error("a stamp for a key outside the config was loaded")
	}
	if logs.String() != "" {
		t.Errorf("a valid state file was logged as a problem: %q", logs.String())
	}
}

func TestConsumerKeyAuthMiddleware(t *testing.T) {
	good, goodHash, _ := GenerateKey()
	disabled, disabledHash, _ := GenerateKey()
	limited, limitedHash, _ := GenerateKey()

	cfg := keyConfig(t,
		config.APIKey{Name: "fleet", KeyHash: goodHash, Accounts: []string{"main"}},
		config.APIKey{Name: "off", KeyHash: disabledHash, Disabled: true},
		config.APIKey{Name: "limited", KeyHash: limitedHash, RPM: 2},
	)
	mgr := newMgr(t, cfg)

	var mu sync.Mutex
	var scope []string
	var name string
	handler := ConsumerKeyAuth(NewKeyStore(mgr, nil))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		scope, name = KeyScope(r), KeyName(r)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))

	// No keys configured: open access (lab mode).
	open := ConsumerKeyAuth(NewKeyStore(newMgr(t, config.Default()), nil))(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	rec := httptest.NewRecorder()
	open.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/chat/completions", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("open mode: code=%d", rec.Code)
	}

	// One good request to verify scope/name attribution.
	recGood := httptest.NewRecorder()
	reqGood := httptest.NewRequest("POST", "/v1/chat/completions", nil)
	reqGood.Header.Set("Authorization", "Bearer "+good)
	handler.ServeHTTP(recGood, reqGood)
	if recGood.Code != http.StatusOK {
		t.Fatalf("good key: code = %d", recGood.Code)
	}
	mu.Lock()
	gotScope, gotName := scope, name
	mu.Unlock()
	if len(gotScope) != 1 || gotScope[0] != "main" {
		t.Errorf("key scope = %v", gotScope)
	}
	if gotName != "fleet" {
		t.Errorf("key name = %q", gotName)
	}

	for _, tc := range []struct {
		name   string
		key    string
		repeat int
		want   int
	}{
		{"good key", good, 1, 200},
		{"good key again", good, 1, 200},
		{"wrong key", "sk-hangar-nope", 1, 401},
		{"disabled key", disabled, 1, 401},
		{"missing key", "", 1, 401},
		{"rate limited 3rd use", limited, 3, 429},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var last int
			for i := 0; i < tc.repeat; i++ {
				rec := httptest.NewRecorder()
				req := httptest.NewRequest("POST", "/v1/chat/completions", nil)
				if tc.key != "" {
					req.Header.Set("Authorization", "Bearer "+tc.key)
				}
				handler.ServeHTTP(rec, req)
				last = rec.Code
			}
			if last != tc.want {
				t.Errorf("code = %d, want %d", last, tc.want)
			}
		})
	}
}

// TestConsumerKeyAuthObservedRejections: the observer sees each refusal code
// before the response is written, and successful requests report nothing.
func TestConsumerKeyAuthObservedRejections(t *testing.T) {
	cfg := config.Default()
	cfg.APIKeys = []config.APIKey{{Name: "fleet", KeyHash: HashKey("good-key"), RPM: 1}}
	ks := NewKeyStore(newMgr(t, cfg), slog.New(slog.NewTextHandler(os.Stderr, nil)))

	var seen []string
	handler := ConsumerKeyAuthObserved(ks, func(_ *http.Request, code string) {
		seen = append(seen, code)
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	call := func(token string) int {
		req := httptest.NewRequest("POST", "/v1/chat/completions", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Code
	}

	if code := call("wrong-key"); code != http.StatusUnauthorized {
		t.Fatalf("invalid key = %d, want 401", code)
	}
	if len(seen) != 1 || seen[0] != RejectInvalidKey {
		t.Fatalf("observer saw %v, want [%s]", seen, RejectInvalidKey)
	}
	if code := call("good-key"); code != http.StatusOK {
		t.Fatalf("valid key = %d, want 200", code)
	}
	if len(seen) != 1 {
		t.Fatalf("successful request reported a rejection: %v", seen)
	}
	if code := call("good-key"); code != http.StatusTooManyRequests {
		t.Fatalf("rate-limited key = %d, want 429", code)
	}
	if len(seen) != 2 || seen[1] != RejectKeyRateLimited {
		t.Fatalf("observer saw %v, want the rate-limit code", seen)
	}
}

// TestConsumerKeyAuthNilObserver: the plain middleware keeps working with no
// observer configured.
func TestConsumerKeyAuthNilObserver(t *testing.T) {
	cfg := config.Default()
	cfg.APIKeys = []config.APIKey{{Name: "fleet", KeyHash: HashKey("good-key")}}
	ks := NewKeyStore(newMgr(t, cfg), nil)
	handler := ConsumerKeyAuth(ks)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest("POST", "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer good-key")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("code = %d, want 204", rec.Code)
	}
}

// TestConsumerKeyAuthObservedReportsRejections pins the telemetry seam: each
// refused key is reported once with its fixed code, and accepted traffic is
// not reported.
func TestConsumerKeyAuthObservedReportsRejections(t *testing.T) {
	cfg := config.Default()
	cfg.APIKeys = []config.APIKey{{Name: "fleet", KeyHash: HashKey("good-key")}}
	mgr := newMgr(t, cfg)

	var codes []string
	guard := ConsumerKeyAuthObserved(NewKeyStore(mgr, nil), func(_ *http.Request, code string) {
		codes = append(codes, code)
	})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	cases := []struct {
		name  string
		token string
		want  int
	}{
		{"missing", "", http.StatusUnauthorized},
		{"wrong", "nope", http.StatusUnauthorized},
		{"accepted", "good-key", http.StatusOK},
	}
	for _, tc := range cases {
		req := httptest.NewRequest("GET", "/v1/models", nil)
		if tc.token != "" {
			req.Header.Set("Authorization", "Bearer "+tc.token)
		}
		rec := httptest.NewRecorder()
		guard.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%s code = %d, want %d", tc.name, rec.Code, tc.want)
		}
	}
	want := []string{RejectInvalidKey, RejectInvalidKey}
	if len(codes) != len(want) || codes[0] != want[0] || codes[1] != want[1] {
		t.Fatalf("observer codes = %v, want %v", codes, want)
	}
}
