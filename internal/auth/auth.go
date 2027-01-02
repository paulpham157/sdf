// Package auth issues and verifies the per-user tokens sdf-server accepts.
//
// A token is sdf_<kind>_<id>_<secret><crc>. The store keeps only
// HMAC-SHA-256(pepper, secret). The pepper is a 0600 file outside the
// database.
package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	"github.com/paulpham157/sdf/internal/sdfhome"
	"github.com/paulpham157/sdf/internal/store"
)

// Scopes a token can hold.
const (
	ScopeIngest   = "ingest:write"
	ScopeQuery    = "query:read"
	ScopeModerate = "ledger:moderate"
	ScopeAdmin    = "admin:*"
)

// CreateHint names the command that makes a token.
const CreateHint = "run `sdf token create --kind a --user NAME` on this host"

const (
	alphabet  = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	idLen     = 16
	secretLen = 43
	crcLen    = 6
	pepperLen = 32
	tokenLen  = len("sdf_k_") + idLen + 1 + secretLen + crcLen
)

var idEncoding = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// ErrUnauthenticated covers every refused credential, so a caller cannot
// tell an unknown id from a wrong secret or a revoked token.
var ErrUnauthenticated = errors.New("unauthenticated")

// Scopes returns the scopes of a token kind, or nil for an unknown kind.
func Scopes(kind string) []string {
	switch kind {
	case "u":
		return []string{ScopeIngest}
	case "q":
		return []string{ScopeQuery}
	case "r":
		return []string{ScopeQuery, ScopeModerate}
	case "a":
		return []string{ScopeAdmin}
	}
	return nil
}

// Principal is the verified holder of one token.
type Principal struct {
	ID      string
	TokenID string
	Kind    string
}

// Can reports whether p holds scope.
func (p Principal) Can(scope string) bool {
	for _, s := range Scopes(p.Kind) {
		if s == scope || s == ScopeAdmin {
			return true
		}
	}
	return false
}

func base62(n *big.Int, width int) string {
	out := []byte(strings.Repeat("0", width))
	v, m, b := new(big.Int).Set(n), new(big.Int), big.NewInt(62)
	for i := width - 1; i >= 0; i-- {
		v.DivMod(v, b, m)
		out[i] = alphabet[m.Int64()]
	}
	return string(out)
}

func checksum(body string) string {
	return base62(new(big.Int).SetUint64(uint64(crc32.ChecksumIEEE([]byte(body)))), crcLen)
}

func randBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func generate(kind string) (token, id, secret string) {
	id = idEncoding.EncodeToString(randBytes(10))
	secret = base62(new(big.Int).SetBytes(randBytes(32)), secretLen)
	body := "sdf_" + kind + "_" + id + "_" + secret
	return body + checksum(body), id, secret
}

func parse(token string) (kind, id, secret string, ok bool) {
	if len(token) != tokenLen {
		return "", "", "", false
	}
	parts := strings.Split(token, "_")
	if len(parts) != 4 || parts[0] != "sdf" || Scopes(parts[1]) == nil || len(parts[2]) != idLen {
		return "", "", "", false
	}
	if _, err := idEncoding.DecodeString(parts[2]); err != nil {
		return "", "", "", false
	}
	for i := 0; i < len(parts[3]); i++ {
		if strings.IndexByte(alphabet, parts[3][i]) < 0 {
			return "", "", "", false
		}
	}
	body := token[:tokenLen-crcLen]
	if checksum(body) != token[tokenLen-crcLen:] {
		return "", "", "", false
	}
	return parts[1], parts[2], parts[3][:secretLen], true
}

// WellFormed reports whether token has the shape and checksum of an sdf token.
func WellFormed(token string) bool {
	_, _, _, ok := parse(token)
	return ok
}

// PepperPath is where the pepper lives.
func PepperPath() (string, error) {
	home, err := sdfhome.UserHome()
	if err != nil {
		return "", err
	}
	dir, err := sdfhome.ConfigDir(home)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "auth-pepper"), nil
}

// CheckPrivate refuses a secret file that group or others can access.
func CheckPrivate(path string, mode fs.FileMode) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	if mode.Perm()&0o177 != 0 {
		return fmt.Errorf("%s has mode %04o; it must be 0600 or stricter (chmod 600 %s)", path, mode.Perm(), path)
	}
	return nil
}

func readPepper(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if err := CheckPrivate(path, info.Mode()); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	pepper, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(pepper) != pepperLen {
		return nil, fmt.Errorf("%s is not a 32-byte pepper", path)
	}
	return pepper, nil
}

// writePepper creates the pepper file directly. It is a secret and must
// not be copied into the backup journal.
func writePepper(path string) ([]byte, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return readPepper(path)
	}
	if err != nil {
		return nil, err
	}
	pepper := randBytes(pepperLen)
	err = f.Chmod(0o600)
	if err == nil {
		_, err = f.WriteString(hex.EncodeToString(pepper) + "\n")
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
		return nil, err
	}
	return pepper, nil
}

func mac(pepper []byte, secret string) []byte {
	m := hmac.New(sha256.New, pepper)
	m.Write([]byte(secret))
	return m.Sum(nil)
}

func validUser(user string) error {
	if user == "" || len(user) > 128 {
		return errors.New("--user must be 1 to 128 bytes")
	}
	for _, r := range user {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return errors.New("--user must not contain spaces or control characters")
		}
	}
	return nil
}

// Create issues a token. The first call makes the pepper. When the pepper
// is gone, tokens issued under the old one can never verify and are
// revoked; revoked counts them.
func Create(db *store.Store, kind, user string) (token, id string, revoked int64, err error) {
	if Scopes(kind) == nil {
		return "", "", 0, errors.New("--kind must be u, q, r, or a")
	}
	if err := validUser(user); err != nil {
		return "", "", 0, err
	}
	path, err := PepperPath()
	if err != nil {
		return "", "", 0, err
	}
	if err := db.EnsureAuthSchema(); err != nil {
		return "", "", 0, err
	}
	pepper, err := readPepper(path)
	if errors.Is(err, fs.ErrNotExist) {
		if revoked, err = db.RevokeAllAuthTokens(); err != nil {
			return "", "", 0, err
		}
		pepper, err = writePepper(path)
	}
	if err != nil {
		return "", "", 0, err
	}
	token, id, secret := generate(kind)
	err = db.InsertAuthToken(store.AuthToken{ID: id, PrincipalID: user, Kind: kind, SecretHMAC: mac(pepper, secret)})
	if err != nil {
		return "", "", 0, err
	}
	return token, id, revoked, nil
}

// Verifier checks tokens against the store on every call.
type Verifier struct {
	db     *store.Store
	pepper []byte
	dummy  []byte
}

// Open returns a Verifier when a pepper and at least one active token exist.
func Open(db *store.Store) (*Verifier, error) {
	path, err := PepperPath()
	if err != nil {
		return nil, err
	}
	pepper, err := readPepper(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("no token pepper at %s; %s", path, CreateHint)
	}
	if err != nil {
		return nil, fmt.Errorf("%w; fix it or %s", err, CreateHint)
	}
	if err := db.EnsureAuthSchema(); err != nil {
		return nil, err
	}
	n, err := db.ActiveAuthTokens()
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, fmt.Errorf("no active token in %s; %s", store.AbsPath(db.Path()), CreateHint)
	}
	return &Verifier{db: db, pepper: pepper, dummy: mac(pepper, hex.EncodeToString(randBytes(32)))}, nil
}

// Verify checks a token. An unknown id still computes and compares an HMAC.
func (v *Verifier) Verify(token string) (Principal, error) {
	kind, id, secret, shaped := parse(token)
	row, found, err := v.db.LookupAuthToken(id)
	want := v.dummy
	if found {
		want = row.SecretHMAC
	}
	match := hmac.Equal(mac(v.pepper, secret), want)
	if err != nil {
		return Principal{}, err
	}
	if !shaped || !found || !match || row.Kind != kind || row.RevokedAt != "" {
		return Principal{}, ErrUnauthenticated
	}
	return Principal{ID: row.PrincipalID, TokenID: row.ID, Kind: row.Kind}, nil
}

// Active returns the holder of token id while that token is not revoked.
func (v *Verifier) Active(id string) (Principal, error) {
	row, found, err := v.db.LookupAuthToken(id)
	if err != nil {
		return Principal{}, err
	}
	if !found || row.RevokedAt != "" {
		return Principal{}, ErrUnauthenticated
	}
	return Principal{ID: row.PrincipalID, TokenID: row.ID, Kind: row.Kind}, nil
}

// Bearer returns the credential in an Authorization header.
func Bearer(header string) string {
	scheme, param, ok := strings.Cut(strings.TrimSpace(header), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(param)
}
