package deviceaccess

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"clawbench/internal/store"
)

var (
	ErrNotFound = errors.New("device access resource not found")
	ErrInvalid  = errors.New("invalid device access resource")
	// ErrNativeNotRevocable means RevokeDevice was called for a kind=native
	// device. A native device (the server's own host and every connected
	// client) is registered automatically from the login session plus the
	// client's stable local id and has no revoke path: only a separately
	// deployed connector, which pairs with a code and holds a bearer
	// credential, can be revoked.
	ErrNativeNotRevocable = errors.New("native devices cannot be revoked")
)

// Stream protocols a device carries. The set is closed: a stream target is
// either a TCP endpoint the device dials (ssh) or a serial port on the device
// itself.
const (
	ProtoSSH    = "ssh"
	ProtoSerial = "serial"
)

// Device kinds.
const (
	kindNative    = "native"
	kindConnector = "connector"
)

// maxLocalIDLen bounds the client-supplied local id: the stable id a native
// client keeps for its installation and reports with its login session.
const maxLocalIDLen = 128

// validCapabilities is the closed set of capability bits a device may declare.
// tcp_stream is the data-plane bit (the device can dial a target and relay
// bytes); serial is the device's own UART (a serial line plugged into it);
// tcp_probe and lan_scan back the probe and LAN-scan commands; port_scan backs
// listen_ports (enumerating the device's own listening TCP ports — only a
// device that can read its OS's socket table declares it); tcp_listen backs the
// listen / unlisten commands (the device opens a local TCP listener and hands
// every accepted connection to the server, which dials the mapping's target).
var validCapabilities = map[string]bool{
	"tcp_probe":  true,
	"lan_scan":   true,
	"port_scan":  true,
	"tcp_stream": true,
	"tcp_listen": true,
	"serial":     true,
}

// Device is one bridge device. kind=native is the server's own host and every
// connected client (registered automatically from the login session, keyed by
// the client's stable local id); kind=connector is a separately deployed
// bridge that paired with a one-time code and authenticates with a bearer
// credential.
type Device struct {
	ID           string   `json:"id"`
	LocalID      string   `json:"local_id"`
	Name         string   `json:"name"`
	Kind         string   `json:"kind"`
	Platform     string   `json:"platform,omitempty"`
	Capabilities []string `json:"capabilities"`
	Online       bool     `json:"online"`
	Revoked      bool     `json:"revoked"`
	Generation   int64    `json:"generation"`
	LastSeenAt   string   `json:"last_seen_at,omitempty"`
	// NameCustomized is set once the user renames the device in the UI. A
	// reported name (native reconnect / bridge hostname) never overwrites a
	// customized one; only the rename path sets it.
	NameCustomized bool `json:"name_customized"`
}

// deviceColumns is the canonical column list for materializing a Device. Every
// query that reads a device selects exactly these columns, in this order, and
// decodes them with scanDevice.
const deviceColumns = `id, local_id, name, kind, platform, capabilities, revoked, generation, COALESCE(last_seen_at, ''), name_customized`

// rowScanner is the Scan surface shared by *sql.Rows and *sql.Row.
type rowScanner interface {
	Scan(dest ...any) error
}

// scanDevice reads one row selected with deviceColumns. Online is left false:
// it depends on the live broker, so the caller fills it.
func scanDevice(sc rowScanner) (Device, error) {
	var d Device
	var caps string
	var revoked, customized int
	if err := sc.Scan(&d.ID, &d.LocalID, &d.Name, &d.Kind, &d.Platform, &caps, &revoked, &d.Generation, &d.LastSeenAt, &customized); err != nil {
		return Device{}, err
	}
	d.Revoked = revoked != 0
	d.NameCustomized = customized != 0
	var err error
	d.Capabilities, err = unmarshalCapabilities(caps)
	if err != nil {
		return Device{}, err
	}
	return d, nil
}

func newID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// normalizeLocalID trims and validates a client-supplied local id. It is the
// stable id a native client keeps for its installation, so anything empty,
// over-long, or carrying whitespace, control characters or path separators is
// refused rather than silently stored.
func normalizeLocalID(raw string) (string, error) {
	id := strings.TrimSpace(raw)
	if id == "" || len(id) > maxLocalIDLen {
		return "", ErrInvalid
	}
	for _, r := range id {
		if r <= ' ' || r == 0x7f || r == '/' || r == '\\' {
			return "", ErrInvalid
		}
	}
	return id, nil
}

// filterCapabilities keeps the known capability bits, in the caller's order,
// dropping unknown or repeated ones: a client reporting a bit this server does
// not know must not fail its automatic registration.
func filterCapabilities(caps []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, c := range caps {
		if validCapabilities[c] && !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out
}

// truncateRunes cuts s to at most max runes (runes, not bytes: a byte cut in
// the middle of a multi-byte name would store invalid UTF-8).
func truncateRunes(s string, limit int) string {
	if r := []rune(s); len(r) > limit {
		return string(r[:limit])
	}
	return s
}

// RegisterDevice creates a device row without returning its bearer credential
// (the paired-connector path; the native path uses EnsureNativeDevice).
func RegisterDevice(localID, name, kind, platform string, capabilities []string) (Device, error) {
	device, _, err := RegisterDeviceCredential(localID, name, kind, platform, capabilities)
	return device, err
}

// RegisterDeviceCredential creates a stable device ID and returns a one-time
// bearer credential. Only its SHA-256 hash is persisted.
//
// localID is the client's own stable per-installation id. It may be empty: a
// separately deployed connector has none, and its identity comes from the
// credential. name must be non-empty; kind is "native" or "connector".
func RegisterDeviceCredential(localID, name, kind, platform string, capabilities []string) (Device, string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 || (kind != kindNative && kind != kindConnector) {
		return Device{}, "", ErrInvalid
	}
	if localID != "" {
		normalized, err := normalizeLocalID(localID)
		if err != nil {
			return Device{}, "", err
		}
		localID = normalized
	}
	if capabilities == nil {
		capabilities = []string{}
	}
	capJSON, err := marshalCapabilities(capabilities)
	if err != nil {
		return Device{}, "", err
	}
	id, err := newID()
	if err != nil {
		return Device{}, "", err
	}
	var secret [32]byte
	if _, err = rand.Read(secret[:]); err != nil {
		return Device{}, "", fmt.Errorf("generate device credential: %w", err)
	}
	credential := hex.EncodeToString(secret[:])
	credentialHash := hashCredential(credential)
	platform = strings.TrimSpace(platform)
	_, err = store.WriteExec(`INSERT INTO connection_devices(id, local_id, name, kind, platform, capabilities, credential_hash)
		VALUES(?, ?, ?, ?, ?, ?, ?)`, id, localID, name, kind, platform, capJSON, credentialHash)
	if err != nil {
		return Device{}, "", fmt.Errorf("register device: %w", err)
	}
	return Device{ID: id, LocalID: localID, Name: name, Kind: kind, Platform: platform, Capabilities: capabilities, Generation: 1}, credential, nil
}

// EnsureNativeDevice registers or updates the bridge device for a native
// client's login session: the server's own host and every connected client
// become a bridge automatically, without a pairing code.
//
// The lookup key is the client's stable local id together with kind=native. An
// existing row keeps its ID (that identity is what its command channel and open
// streams are bound to); only what the caller supplied is overwritten: name and
// platform when non-empty, capabilities when any were reported (unknown bits
// are dropped — the closed list is validCapabilities). A missing row is
// inserted with a random ID, an empty credential_hash (native devices
// authenticate by the login session, never a bearer credential) and generation
// 1.
//
// localID is required: an empty, over-long or whitespace-carrying local id is
// ErrInvalid, not a silently anonymous device.
func EnsureNativeDevice(localID, name, platform string, capabilities []string) (Device, error) {
	localID, err := normalizeLocalID(localID)
	if err != nil {
		return Device{}, err
	}
	name = truncateRunes(strings.TrimSpace(name), 100)
	platform = strings.TrimSpace(platform)

	capsProvided := len(capabilities) > 0
	var capsJSON string
	if capsProvided {
		capsJSON, err = marshalCapabilities(filterCapabilities(capabilities))
		if err != nil {
			return Device{}, err
		}
	}

	// One write transaction under the write lock: the unprefixed "look up then
	// insert" would let two reconnects for the same local id both see no row
	// and one of them die on the unique index.
	tx, err := store.WriteBegin()
	if err != nil {
		return Device{}, fmt.Errorf("ensure native device: %w", err)
	}
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()

	var id, curName, curPlatform, curCaps string
	var curCustomized int
	err = tx.QueryRowContext(context.Background(), `SELECT id, name, platform, capabilities, name_customized FROM connection_devices
		WHERE local_id = ? AND kind = ?`, localID, kindNative).
		Scan(&id, &curName, &curPlatform, &curCaps, &curCustomized)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		id, err = newID()
		if err != nil {
			return Device{}, err
		}
		insertCaps := "[]"
		if capsProvided {
			insertCaps = capsJSON
		}
		if _, err = tx.ExecContext(context.Background(), `INSERT INTO connection_devices(id, local_id, name, kind, platform, capabilities, credential_hash, generation)
			VALUES(?, ?, ?, ?, ?, ?, '', 1)`, id, localID, name, kindNative, platform, insertCaps); err != nil {
			return Device{}, fmt.Errorf("ensure native device: insert: %w", err)
		}
	case err != nil:
		return Device{}, fmt.Errorf("ensure native device: look up: %w", err)
	default:
		// A user-chosen name wins over whatever the client reports on every
		// reconnect; the reported name only fills in the default.
		if name != "" && curCustomized == 0 {
			curName = name
		}
		if platform != "" {
			curPlatform = platform
		}
		if capsProvided {
			curCaps = capsJSON
		}
		if _, err = tx.ExecContext(context.Background(), `UPDATE connection_devices
			SET name = ?, platform = ?, capabilities = ?, updated_at = CURRENT_TIMESTAMP
			WHERE id = ?`, curName, curPlatform, curCaps, id); err != nil {
			return Device{}, fmt.Errorf("ensure native device: update: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return Device{}, fmt.Errorf("ensure native device: commit: %w", err)
	}
	return GetDevice(id)
}

// RenameDevice sets the user-chosen display name of a device and marks it
// customized so a client-reported name (native reconnect / bridge hostname)
// never overwrites it again. The identity (ID, local_id, credential, mappings,
// channel) is untouched — the name is only a label.
func RenameDevice(deviceID, name string) (Device, error) {
	deviceID = strings.TrimSpace(deviceID)
	name = strings.TrimSpace(name)
	if deviceID == "" || name == "" || utf8.RuneCountInString(name) > 100 {
		return Device{}, ErrInvalid
	}
	res, err := store.WriteExec(`UPDATE connection_devices
		SET name = ?, name_customized = 1, updated_at = CURRENT_TIMESTAMP
		WHERE id = ?`, name, deviceID)
	if err != nil {
		return Device{}, fmt.Errorf("rename device: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Device{}, fmt.Errorf("count renamed devices: %w", err)
	}
	if n == 0 {
		return Device{}, ErrNotFound
	}
	return GetDevice(deviceID)
}

// ReportDeviceName applies a name a device reports about itself (a standalone
// bridge sending its hostname on reconnect). It is a no-op once the user has
// customized the name: the reported value is only the default.
func ReportDeviceName(deviceID, name string) error {
	name = truncateRunes(strings.TrimSpace(name), 100)
	if deviceID == "" || name == "" {
		return nil
	}
	_, err := store.WriteExec(`UPDATE connection_devices
		SET name = ?, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND name_customized = 0`, name, deviceID)
	if err != nil {
		return fmt.Errorf("report device name: %w", err)
	}
	return nil
}

// HasCapability reports whether the device carries the named capability bit.
func (d Device) HasCapability(name string) bool {
	for _, c := range d.Capabilities {
		if c == name {
			return true
		}
	}
	return false
}

// GetDevice returns one device by its stable ID, or ErrNotFound. It is the
// per-request lookup the handlers use to re-check scope, revocation and
// capability bits (a list result is never an authorization).
func GetDevice(deviceID string) (Device, error) {
	if deviceID == "" {
		return Device{}, ErrNotFound
	}
	d, err := scanDevice(store.ReadDB().QueryRow(
		`SELECT `+deviceColumns+` FROM connection_devices WHERE id = ?`, deviceID))
	if errors.Is(err, sql.ErrNoRows) {
		return Device{}, ErrNotFound
	}
	if err != nil {
		return Device{}, fmt.Errorf("get device: %w", err)
	}
	d.Online = DefaultBroker().IsOnline(d.ID) && !d.Revoked
	return d, nil
}

func ListDevices() ([]Device, error) {
	rows, err := store.ReadDB().Query(`SELECT ` + deviceColumns + ` FROM connection_devices ORDER BY name, id`)
	if err != nil {
		return nil, fmt.Errorf("list devices: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []Device{}
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, fmt.Errorf("scan device: %w", err)
		}
		// Online means a live, authenticated command channel — not merely a
		// recent heartbeat. A heartbeat only proves the credential was valid at
		// that moment; a device with no channel cannot answer commands.
		d.Online = DefaultBroker().IsOnline(d.ID) && !d.Revoked
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate devices: %w", err)
	}
	return out, nil
}

func hashCredential(credential string) string {
	sum := sha256.Sum256([]byte(credential))
	return hex.EncodeToString(sum[:])
}

func AuthenticateDevice(credential string) (Device, error) {
	if len(credential) != 64 {
		return Device{}, ErrNotFound
	}
	d, err := scanDevice(store.ReadDB().QueryRow(
		`SELECT `+deviceColumns+` FROM connection_devices WHERE credential_hash = ?`, hashCredential(credential)))
	if errors.Is(err, sql.ErrNoRows) {
		return Device{}, ErrNotFound
	}
	if err != nil {
		return Device{}, fmt.Errorf("authenticate device: %w", err)
	}
	if d.Revoked {
		return Device{}, ErrNotFound
	}
	return d, nil
}

// RevokeDevice revokes a paired connector: revoked = 1 and generation + 1, so a
// command channel bound to the old generation is refused from then on.
//
// A kind=native device is refused with ErrNativeNotRevocable: it is registered
// automatically from the login session and stops being a bridge when the
// client logs out or disconnects; there is no revoke path for it.
func RevokeDevice(deviceID string) error {
	if deviceID == "" {
		return ErrNotFound
	}
	var kind string
	err := store.ReadDB().QueryRow(`SELECT kind FROM connection_devices WHERE id = ?`, deviceID).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("look up device kind: %w", err)
	}
	if kind == kindNative {
		return ErrNativeNotRevocable
	}
	res, err := store.WriteExec(`UPDATE connection_devices SET revoked = 1, generation = generation + 1,
		updated_at = CURRENT_TIMESTAMP WHERE id = ?`, deviceID)
	if err != nil {
		return fmt.Errorf("revoke device: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("count revoked devices: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func TouchDevice(deviceID string, generation int64) error {
	res, err := store.WriteExec(`UPDATE connection_devices SET last_seen_at = ?, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND generation = ? AND revoked = 0`, time.Now().UTC().Format(time.RFC3339Nano), deviceID, generation)
	if err != nil {
		return fmt.Errorf("touch device: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("count touched devices: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func marshalCapabilities(caps []string) (string, error) {
	seen := map[string]bool{}
	for _, c := range caps {
		if c == "" || len(c) > 64 || seen[c] || !validCapabilities[c] {
			return "", ErrInvalid
		}
		seen[c] = true
	}
	var b strings.Builder
	b.WriteByte('[')
	for i, c := range caps {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('"')
		b.WriteString(c)
		b.WriteByte('"')
	}
	b.WriteByte(']')
	return b.String(), nil
}

func unmarshalCapabilities(s string) ([]string, error) {
	var caps []string
	if err := json.Unmarshal([]byte(s), &caps); err != nil {
		return nil, fmt.Errorf("decode device capabilities: %w", err)
	}
	return caps, nil
}
