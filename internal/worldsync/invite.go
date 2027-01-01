package worldsync

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	invitePrefixPlain = "MHINV1-"
	invitePrefixPIN   = "MHINV1P-"
)

// ErrInviteNeedsPIN is returned when decoding a PIN-protected invite without the correct PIN.
var ErrInviteNeedsPIN = errors.New("this invite code is protected by a PIN")

// ErrInviteInvalidPIN is returned when the supplied PIN cannot decrypt the invite code.
var ErrInviteInvalidPIN = errors.New("incorrect invite PIN")

// InvitePayload bundles everything a friend's MineHost needs to auto-setup a synced server.
type InvitePayload struct {
	Version            int          `json:"v"`
	ServerName         string       `json:"serverName"`
	ServerType         string       `json:"serverType"`
	MCVersion          string       `json:"mcVersion"`
	Port               int          `json:"port"`
	MemoryMB           int          `json:"memoryMB"`
	MOTD               string       `json:"motd,omitempty"`
	OnlineMode         bool         `json:"onlineMode"`
	Provider           ProviderType `json:"provider"`
	FolderPath         string       `json:"folderPath,omitempty"`
	WebDAVURL          string       `json:"webdavUrl,omitempty"`
	WebDAVUser         string       `json:"webdavUser,omitempty"`
	WebDAVPass         string       `json:"webdavPass,omitempty"`
	GitHubRepo         string       `json:"githubRepo,omitempty"`
	GitHubToken        string       `json:"githubToken,omitempty"`
	IncludeAddons      bool         `json:"includeAddons"`
	AutoPullOnAppOpen  bool         `json:"autoPullOnAppOpen"`
	AutoPushOnAppClose bool         `json:"autoPushOnAppClose"`
	StopOnlyIfEmpty    bool         `json:"stopOnlyIfEmpty"`
	OwnerMachineID     string       `json:"ownerMachineId"`
	OwnerHostName      string       `json:"ownerHostName"`
	GrantRole          MemberRole   `json:"grantRole"`
	FriendUsername     string       `json:"friendUsername,omitempty"`
	CreatedAt          string       `json:"createdAt"`
}

// InvitePreview is the safe summary shown to a friend before accepting an invite (no secrets).
type InvitePreview struct {
	ServerName     string       `json:"serverName"`
	ServerType     string       `json:"serverType"`
	MCVersion      string       `json:"mcVersion"`
	Port           int          `json:"port"`
	MemoryMB       int          `json:"memoryMB"`
	OnlineMode     bool         `json:"onlineMode"`
	Provider       ProviderType `json:"provider"`
	OwnerHostName  string       `json:"ownerHostName"`
	GrantRole      MemberRole   `json:"grantRole"`
	FriendUsername string       `json:"friendUsername,omitempty"`
	CreatedAt      string       `json:"createdAt"`
	PINProtected   bool         `json:"pinProtected"`
}

// Preview converts InvitePayload into a secret-free summary.
func (p InvitePayload) Preview(pinProtected bool) InvitePreview {
	return InvitePreview{
		ServerName:     p.ServerName,
		ServerType:     p.ServerType,
		MCVersion:      p.MCVersion,
		Port:           p.Port,
		MemoryMB:       p.MemoryMB,
		OnlineMode:     p.OnlineMode,
		Provider:       p.Provider,
		OwnerHostName:  p.OwnerHostName,
		GrantRole:      p.GrantRole,
		FriendUsername: p.FriendUsername,
		CreatedAt:      p.CreatedAt,
		PINProtected:   pinProtected,
	}
}

// IsPINProtected returns true if the invite code requires a PIN to decode.
func IsPINProtected(code string) bool {
	return strings.HasPrefix(cleanInviteCode(code), invitePrefixPIN)
}

func cleanInviteCode(code string) string {
	// Strip surrounding whitespace/newlines users might get when copying from chat apps.
	r := strings.NewReplacer(" ", "", "\n", "", "\r", "", "\t", "")
	return r.Replace(strings.TrimSpace(code))
}

// derivePINKey derives a 32-byte AES-256 key from a user PIN and random salt using iterated SHA-256.
func derivePINKey(pin string, salt []byte) []byte {
	sum := sha256.New()
	sum.Write(salt)
	sum.Write([]byte(pin))
	key := sum.Sum(nil)
	for i := 0; i < 10000; i++ {
		h := sha256.New()
		h.Write(key)
		h.Write(salt)
		key = h.Sum(nil)
	}
	return key
}

// EncodeInvite serializes an InvitePayload into a copy-pasteable MineHost invite code.
// When pin is non-empty, the payload is encrypted with AES-256-GCM.
func EncodeInvite(payload InvitePayload, pin string) (string, error) {
	if payload.Version == 0 {
		payload.Version = 1
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("encode invite: %w", err)
	}
	pin = strings.TrimSpace(pin)
	if pin == "" {
		return invitePrefixPlain + base64.RawURLEncoding.EncodeToString(raw), nil
	}

	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	block, err := aes.NewCipher(derivePINKey(pin, salt))
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	ct := gcm.Seal(nil, nonce, raw, nil)
	blob := make([]byte, 0, len(salt)+len(nonce)+len(ct))
	blob = append(blob, salt...)
	blob = append(blob, nonce...)
	blob = append(blob, ct...)
	return invitePrefixPIN + base64.RawURLEncoding.EncodeToString(blob), nil
}

// DecodeInvite parses an InvitePayload from a MineHost invite code.
func DecodeInvite(code, pin string) (InvitePayload, error) {
	clean := cleanInviteCode(code)
	var raw []byte
	var err error

	switch {
	case strings.HasPrefix(clean, invitePrefixPlain):
		b64 := strings.TrimPrefix(clean, invitePrefixPlain)
		raw, err = base64.RawURLEncoding.DecodeString(b64)
		if err != nil {
			return InvitePayload{}, fmt.Errorf("invalid invite code: %w", err)
		}
	case strings.HasPrefix(clean, invitePrefixPIN):
		pin = strings.TrimSpace(pin)
		if pin == "" {
			return InvitePayload{}, ErrInviteNeedsPIN
		}
		b64 := strings.TrimPrefix(clean, invitePrefixPIN)
		blob, decErr := base64.RawURLEncoding.DecodeString(b64)
		if decErr != nil || len(blob) < 16+12+16 {
			return InvitePayload{}, fmt.Errorf("corrupted PIN-protected invite code")
		}
		salt := blob[:16]
		nonce := blob[16:28]
		ct := blob[28:]
		block, cErr := aes.NewCipher(derivePINKey(pin, salt))
		if cErr != nil {
			return InvitePayload{}, cErr
		}
		gcm, gErr := cipher.NewGCM(block)
		if gErr != nil {
			return InvitePayload{}, gErr
		}
		raw, err = gcm.Open(nil, nonce, ct, nil)
		if err != nil {
			return InvitePayload{}, ErrInviteInvalidPIN
		}
	default:
		return InvitePayload{}, fmt.Errorf("not a valid MineHost invite code (should start with MHINV1- or MHINV1P-)")
	}

	var p InvitePayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return InvitePayload{}, fmt.Errorf("invalid invite data: %w", err)
	}
	if p.ServerType == "" || p.MCVersion == "" {
		return InvitePayload{}, fmt.Errorf("invite is missing server software or Minecraft version")
	}
	if p.GrantRole == "" {
		p.GrantRole = RoleCoHost
	}
	return p, nil
}
