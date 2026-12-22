package oauth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type client struct {
	Name         string    `json:"name"`
	RedirectURIs []string  `json:"redirect_uris"`
	Created      time.Time `json:"created"`
}

type grant struct {
	ClientID string    `json:"client_id"`
	Refresh  bool      `json:"refresh,omitempty"`
	Issued   time.Time `json:"issued"`
	Expires  time.Time `json:"expires"`
}

// diskState is what survives a restart. Tokens are stored only as SHA-256.
type diskState struct {
	Clients map[string]client `json:"clients"`
	Grants  map[string]grant  `json:"grants"`
}

const revokedFile = "revoked-before"

func loadState(dir string) (diskState, error) {
	st := diskState{Clients: map[string]client{}, Grants: map[string]grant{}}
	data, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return st, err
	}
	if st.Clients == nil {
		st.Clients = map[string]client{}
	}
	if st.Grants == nil {
		st.Grants = map[string]grant{}
	}
	return st, nil
}

func writePrivate(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// RevokeAll invalidates every token issued before now. It only writes a marker,
// so it is safe to run while the runtime is serving.
func RevokeAll(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return writePrivate(filepath.Join(dir, revokedFile), []byte(strconv.FormatInt(time.Now().UnixNano(), 10)))
}

// revokedBefore fails closed: an unreadable marker revokes everything.
func revokedBefore(dir string) time.Time {
	data, err := os.ReadFile(filepath.Join(dir, revokedFile))
	if errors.Is(err, fs.ErrNotExist) {
		return time.Time{}
	}
	if err == nil {
		if n, perr := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64); perr == nil {
			return time.Unix(0, n)
		}
	}
	return time.Unix(1<<62, 0)
}

func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
