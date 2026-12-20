package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/wizard815/omi-local/internal/store"
	"golang.org/x/crypto/scrypt"
)

const sN, sR, sP, keyLen = 1 << 15, 8, 1, 32

// SessionLife is how long a sign-in lasts.
const SessionLife = 14 * 24 * time.Hour

const maxFails, lockFor = 5, 15 * time.Minute

func Hash(pw string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	k, err := scrypt.Key([]byte(pw), salt, sN, sR, sP, keyLen)
	if err != nil {
		return "", err
	}
	e := base64.RawStdEncoding
	return fmt.Sprintf("scrypt$%d$%d$%d$%s$%s", sN, sR, sP, e.EncodeToString(salt), e.EncodeToString(k)), nil
}

func Verify(hash, pw string) bool {
	p := strings.Split(hash, "$")
	if len(p) != 6 || p[0] != "scrypt" {
		return false
	}
	n, _ := strconv.Atoi(p[1])
	r, _ := strconv.Atoi(p[2])
	q, _ := strconv.Atoi(p[3])
	e := base64.RawStdEncoding
	salt, err1 := e.DecodeString(p[4])
	want, err2 := e.DecodeString(p[5])
	if err1 != nil || err2 != nil || n == 0 {
		return false
	}
	got, err := scrypt.Key([]byte(pw), salt, n, r, q, len(want))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}

var dummy, _ = Hash("not-a-real-password")

// SetPassword sets a person's password (at least 12 characters) and signs
// out their sessions.
func SetPassword(ctx context.Context, db *store.DB, id int64, pw string) error {
	if len([]rune(pw)) < 12 {
		return errors.New("use at least 12 characters")
	}
	h, err := Hash(pw)
	if err != nil {
		return err
	}
	return db.SetHash(ctx, id, h)
}

var errLogin = errors.New("that name and password don't match")

// Login checks a password and returns a new session token.
func Login(ctx context.Context, db *store.DB, name, pw string) (string, error) {
	id, hash, failed, locked, err := db.LoginRow(ctx, strings.TrimSpace(name))
	if err != nil || hash == "" {
		Verify(dummy, pw)
		return "", errLogin
	}
	now := time.Now()
	if locked > now.Unix() {
		return "", fmt.Errorf("too many tries; wait until %s", time.Unix(locked, 0).Format("15:04"))
	}
	if !Verify(hash, pw) {
		f := failed + 1
		var until int64
		if f >= maxFails {
			until, f = now.Add(lockFor).Unix(), 0
		}
		db.SetFails(ctx, id, f, until)
		return "", errLogin
	}
	db.SetFails(ctx, id, 0, 0)
	return startSession(ctx, db, id)
}

func startSession(ctx context.Context, db *store.DB, id int64) (string, error) {
	tok := NewToken()
	return tok, db.AddSession(ctx, HashToken(tok), id, time.Now().Add(SessionLife).Unix())
}

func NewToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func HashToken(t string) string {
	s := sha256.Sum256([]byte(t))
	return hex.EncodeToString(s[:])
}

// Key prefixes: a device key for a phone, a read key for an app (MCP), a
// calendar key for a calendar app's link (the .ics feed only).
const (
	DevicePrefix   = "omi_dev_"
	ReadPrefix     = "omi_read_"
	CalendarPrefix = "omi_cal_"
)

// NewKey makes a key and saves its hash.
func NewKey(ctx context.Context, db *store.DB, kind string, person int64, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 40 || strings.ContainsAny(name, "\n\r\t") {
		return "", errors.New("give the key a short name, like \"Wizard's phone\"")
	}
	prefix := DevicePrefix
	switch kind {
	case "read":
		prefix = ReadPrefix
	case "calendar":
		prefix = CalendarPrefix
	case "device":
	default:
		return "", errors.New("a key is a device key, a read key or a calendar key")
	}
	k := prefix + NewToken()
	return k, db.AddKey(ctx, HashToken(k), kind, person, name)
}

// Authentik is the house gate: the reverse proxy passes who is signed in as
// X-authentik-* headers plus a shared secret only it knows. Headers without
// the right secret are ignored. The person must already exist in Omi (by
// their Authentik name or Omi name); Omi's role for them stays.
type Authentik struct{ Secret string }

func (a Authentik) User(r *http.Request) string {
	if a.Secret == "" {
		return ""
	}
	got := r.Header.Get("X-Authentik-Gate")
	if got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(a.Secret)) != 1 {
		return ""
	}
	return strings.TrimSpace(r.Header.Get("X-Authentik-Username"))
}
