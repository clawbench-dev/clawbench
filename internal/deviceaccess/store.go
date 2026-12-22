package deviceaccess

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"clawbench/internal/store"
)

var (
	ErrNotFound = errors.New("device access resource not found")
	ErrInvalid  = errors.New("invalid device access resource")
)

type Network struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Device struct {
	ID           string   `json:"id"`
	NetworkID    string   `json:"network_id"`
	Name         string   `json:"name"`
	Kind         string   `json:"kind"`
	Platform     string   `json:"platform,omitempty"`
	Capabilities []string `json:"capabilities"`
	Online       bool     `json:"online"`
	Revoked      bool     `json:"revoked"`
	Generation   int64    `json:"generation"`
	LastSeenAt   string   `json:"last_seen_at,omitempty"`
}

type Service struct {
	ID        string `json:"id"`
	ProjectID int64  `json:"project_id"`
	DeviceID  string `json:"device_id"`
	Name      string `json:"name"`
	Protocol  string `json:"protocol"`
	// Host / Port are the ssh endpoint, derived from Spec for an ssh service
	// (empty / 0 for a serial one). Kept on the wire so existing consumers
	// (probe, stream, the UI list) do not have to know the spec shape.
	Host string `json:"host,omitempty"`
	Port int    `json:"port,omitempty"`
	// Spec is the protocol-specific target description (see servicespec.go).
	Spec ServiceSpec `json:"spec"`
	// SpecKey is the canonical identity (the unique constraint is on it).
	SpecKey string `json:"spec_key,omitempty"`
	// Target is the human-facing "what does this point at" label.
	Target  string `json:"target,omitempty"`
	Enabled bool   `json:"enabled"`
}

// withSpec fills the derived fields (Host/Port for ssh, Target for both) from
// the spec, so every read path returns one consistent shape.
func (s Service) withSpec() Service {
	if s.Protocol == ProtoSSH {
		s.Host, s.Port = s.Spec.Host, s.Spec.Port
	}
	s.Target = s.Spec.TargetLabel(s.Protocol)
	return s
}

func newID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

func CreateNetwork(name string) (Network, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 {
		return Network{}, ErrInvalid
	}
	id, err := newID()
	if err != nil {
		return Network{}, err
	}
	_, err = store.WriteExec("INSERT INTO device_networks(id, name) VALUES(?, ?)", id, name)
	if err != nil {
		return Network{}, fmt.Errorf("create network: %w", err)
	}
	return Network{ID: id, Name: name}, nil
}

func ListNetworks() ([]Network, error) {
	rows, err := store.ReadDB().Query("SELECT id, name FROM device_networks ORDER BY name, id")
	if err != nil {
		return nil, fmt.Errorf("list networks: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []Network{}
	for rows.Next() {
		var n Network
		if err := rows.Scan(&n.ID, &n.Name); err != nil {
			return nil, fmt.Errorf("scan network: %w", err)
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate networks: %w", err)
	}
	return out, nil
}

// RegisterDevice creates a stable, random server identity. It does not bind the
// supplied ID from a websocket client; a later registration protocol must bind
// an authenticated native session to this ID and issue a revocable credential.
func RegisterDevice(networkID, name, kind, platform string, capabilities []string) (Device, error) {
	device, _, err := RegisterDeviceCredential(networkID, name, kind, platform, capabilities)
	return device, err
}

// RegisterDeviceCredential creates a stable device ID and returns a one-time
// bearer credential. Only its SHA-256 hash is persisted.
func RegisterDeviceCredential(networkID, name, kind, platform string, capabilities []string) (Device, string, error) {
	name = strings.TrimSpace(name)
	if networkID == "" || name == "" || len(name) > 100 || (kind != "native" && kind != "connector") {
		return Device{}, "", ErrInvalid
	}
	id, err := newID()
	if err != nil {
		return Device{}, "", err
	}
	if capabilities == nil {
		capabilities = []string{}
	}
	capJSON, err := marshalCapabilities(capabilities)
	if err != nil {
		return Device{}, "", err
	}
	var exists int
	var secret [32]byte
	if _, err = rand.Read(secret[:]); err != nil {
		return Device{}, "", fmt.Errorf("generate device credential: %w", err)
	}
	credential := hex.EncodeToString(secret[:])
	credentialHash := hashCredential(credential)
	if err = store.ReadDB().QueryRow("SELECT 1 FROM device_networks WHERE id = ?", networkID).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
		return Device{}, "", ErrNotFound
	} else if err != nil {
		return Device{}, "", fmt.Errorf("check network: %w", err)
	}
	_, err = store.WriteExec(`INSERT INTO connection_devices(id, network_id, name, kind, platform, capabilities, credential_hash)
		VALUES(?, ?, ?, ?, ?, ?, ?)`, id, networkID, name, kind, strings.TrimSpace(platform), capJSON, credentialHash)
	if err != nil {
		return Device{}, "", fmt.Errorf("register device: %w", err)
	}
	return Device{ID: id, NetworkID: networkID, Name: name, Kind: kind, Platform: platform, Capabilities: capabilities, Generation: 1}, credential, nil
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
	var d Device
	var caps string
	var revoked int
	err := store.ReadDB().QueryRow(`SELECT id, network_id, name, kind, platform, capabilities,
		revoked, generation, COALESCE(last_seen_at, '') FROM connection_devices WHERE id = ?`, deviceID).
		Scan(&d.ID, &d.NetworkID, &d.Name, &d.Kind, &d.Platform, &caps, &revoked, &d.Generation, &d.LastSeenAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Device{}, ErrNotFound
	}
	if err != nil {
		return Device{}, fmt.Errorf("get device: %w", err)
	}
	d.Capabilities, err = unmarshalCapabilities(caps)
	if err != nil {
		return Device{}, err
	}
	d.Revoked = revoked != 0
	d.Online = DefaultBroker().IsOnline(d.ID) && !d.Revoked
	return d, nil
}

func ListDevices() ([]Device, error) {
	rows, err := store.ReadDB().Query(`SELECT id, network_id, name, kind, platform, capabilities,
		revoked, generation, COALESCE(last_seen_at, '') FROM connection_devices ORDER BY name, id`)
	if err != nil {
		return nil, fmt.Errorf("list devices: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []Device{}
	for rows.Next() {
		var d Device
		var caps string
		var revoked int
		if scanErr := rows.Scan(&d.ID, &d.NetworkID, &d.Name, &d.Kind, &d.Platform, &caps, &revoked, &d.Generation, &d.LastSeenAt); scanErr != nil {
			return nil, fmt.Errorf("scan device: %w", scanErr)
		}
		d.Capabilities, err = unmarshalCapabilities(caps)
		if err != nil {
			return nil, err
		}
		d.Revoked = revoked != 0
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

func RegisterService(projectID int64, deviceID, name, protocol string, spec ServiceSpec) (Service, error) {
	name = strings.TrimSpace(name)
	if projectID < 0 || deviceID == "" || name == "" || len(name) > 100 {
		return Service{}, ErrInvalid
	}
	if protocol != ProtoSSH && protocol != ProtoSerial {
		return Service{}, ErrInvalid
	}
	spec.normalise(protocol)
	if err := spec.Validate(protocol); err != nil {
		return Service{}, err
	}
	if err := checkServiceDevice(deviceID, protocol); err != nil {
		return Service{}, err
	}
	specJSON, err := encodeSpec(spec, protocol)
	if err != nil {
		return Service{}, err
	}
	id, err := newID()
	if err != nil {
		return Service{}, err
	}
	host, port := sshEndpoint(protocol, spec)
	_, err = store.WriteExec(`INSERT INTO device_services(id, project_id, device_id, name, protocol, spec, spec_key, host, port)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, projectID, deviceID, name, protocol, specJSON, spec.SpecKey(protocol), host, port)
	if err != nil {
		return Service{}, fmt.Errorf("register service: %w", err)
	}
	return Service{
		ID: id, ProjectID: projectID, DeviceID: deviceID, Name: name, Protocol: protocol,
		Spec: spec, SpecKey: spec.SpecKey(protocol), Enabled: true,
	}.withSpec(), nil
}

// checkServiceDevice verifies the device exists, is not revoked, and (for a
// serial service) declares the `serial` capability — a device without it
// cannot host a serial service at all (design §4.2). The ssh path keeps its
// existing shape: its capability (tcp_probe / tcp_stream) is checked when a
// probe or stream is requested, not at registration.
func checkServiceDevice(deviceID, protocol string) error {
	var revoked int
	var capsRaw string
	if err := store.ReadDB().QueryRow(
		"SELECT revoked, capabilities FROM connection_devices WHERE id = ?", deviceID,
	).Scan(&revoked, &capsRaw); errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return fmt.Errorf("check device: %w", err)
	}
	if revoked != 0 {
		return ErrNotFound
	}
	if protocol != ProtoSerial {
		return nil
	}
	caps, err := unmarshalCapabilities(capsRaw)
	if err != nil {
		return err
	}
	if !hasCapability(caps, "serial") {
		return ErrInvalid
	}
	return nil
}

// sshEndpoint returns the legacy host/port columns for an ssh service (empty /
// 0 for a serial one — those columns exist only for the pre-spec shape).
func sshEndpoint(protocol string, spec ServiceSpec) (string, int) {
	if protocol == ProtoSSH {
		return spec.Host, spec.Port
	}
	return "", 0
}

func UpdateDeviceService(projectID int64, serviceID, name, protocol string, spec ServiceSpec, enabled bool) (Service, error) {
	name = strings.TrimSpace(name)
	if projectID < 0 || serviceID == "" || name == "" || len(name) > 100 {
		return Service{}, ErrInvalid
	}
	if protocol != ProtoSSH && protocol != ProtoSerial {
		return Service{}, ErrInvalid
	}
	spec.normalise(protocol)
	if err := spec.Validate(protocol); err != nil {
		return Service{}, err
	}
	specJSON, err := encodeSpec(spec, protocol)
	if err != nil {
		return Service{}, err
	}
	host, port := "", 0
	if protocol == ProtoSSH {
		host, port = spec.Host, spec.Port
	}
	res, err := store.WriteExec(`UPDATE device_services SET name = ?, protocol = ?, spec = ?, spec_key = ?, host = ?, port = ?, enabled = ?, updated_at = CURRENT_TIMESTAMP
		WHERE project_id = ? AND id = ?`,
		name, protocol, specJSON, spec.SpecKey(protocol), host, port, boolToInt(enabled), projectID, serviceID)
	if err != nil {
		return Service{}, fmt.Errorf("update device service: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Service{}, fmt.Errorf("count updated services: %w", err)
	}
	if n == 0 {
		return Service{}, ErrNotFound
	}
	return GetDeviceService(projectID, serviceID)
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func ListDeviceServices(projectID int64, deviceID string) ([]Service, error) {
	rows, err := store.ReadDB().Query(`SELECT id, project_id, device_id, name, protocol, spec, spec_key, host, port, enabled
		FROM device_services WHERE project_id = ? AND device_id = ? ORDER BY name, id`, projectID, deviceID)
	if err != nil {
		return nil, fmt.Errorf("list device services: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []Service{}
	for rows.Next() {
		s, err := scanService(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate device services: %w", err)
	}
	return out, nil
}

// hasCapability reports whether the device declared one capability.
func hasCapability(caps []string, want string) bool {
	for _, c := range caps {
		if c == want {
			return true
		}
	}
	return false
}

// rowScanner is the Scan surface shared by *sql.Rows and *sql.Row.
type rowScanner interface {
	Scan(dest ...any) error
}

// scanService reads one device_services row and decodes its spec (falling back
// to the legacy host/port columns for a row written before the spec column
// existed).
func scanService(sc rowScanner) (Service, error) {
	var s Service
	var specRaw, specKey, legacyHost string
	var legacyPort, enabled int
	if err := sc.Scan(&s.ID, &s.ProjectID, &s.DeviceID, &s.Name, &s.Protocol,
		&specRaw, &specKey, &legacyHost, &legacyPort, &enabled); err != nil {
		return Service{}, fmt.Errorf("scan device service: %w", err)
	}
	spec, err := decodeSpec(specRaw, legacyHost, legacyPort)
	if err != nil {
		return Service{}, err
	}
	s.Spec = spec
	s.SpecKey = specKey
	s.Enabled = enabled != 0
	return s.withSpec(), nil
}

func GetDeviceService(projectID int64, serviceID string) (Service, error) {
	row := store.ReadDB().QueryRow(`SELECT id, project_id, device_id, name, protocol, spec, spec_key, host, port, enabled
		FROM device_services WHERE project_id = ? AND id = ?`, projectID, serviceID)
	s, err := scanService(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Service{}, ErrNotFound
	}
	if err != nil {
		return Service{}, fmt.Errorf("get device service: %w", err)
	}
	return s, nil
}

func DeleteDeviceService(projectID int64, serviceID string) error {
	res, err := store.WriteExec("DELETE FROM device_services WHERE project_id = ? AND id = ?", projectID, serviceID)
	if err != nil {
		return fmt.Errorf("delete device service: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("count deleted service: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// validTargetHost reports whether host is an acceptable registered target.
//
// Private LAN addresses ARE allowed — reaching a device inside a private
// network is the whole point of a connector. What is refused is the address
// class that turns "reach my service" into "reach the machine I am running on
// or the cloud metadata endpoint":
//
//   - loopback (127.0.0.0/8, ::1): the device itself, or the server's own
//     services if the device is the server host;
//   - link-local (169.254.0.0/16, fe80::/10): includes the cloud metadata
//     address 169.254.169.254;
//   - unspecified (0.0.0.0, ::) and multicast;
//   - the literal name "localhost" (and *.localhost) — the same thing by name.
//
// IPv4-mapped IPv6 (::ffff:127.0.0.1) is normalised by net.ParseIP's To4()
// view before the checks, so it cannot be used to slip a loopback past them.
func validTargetHost(host string) bool { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	if host == "" || strings.ContainsAny(host, " /\\?#@") || strings.Contains(host, "\x00") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return targetIPAllowed(ip)
	}
	// inet_aton accepts far more than ParseIP: a single integer
	// ("2130706433"), a hex/octal form ("0x7f000001", "0177.0.0.1") and short
	// dotted forms ("127.1") all resolve to an address — and "127.1" resolves
	// to 127.0.0.1 on every common resolver. Treating those as "just a
	// hostname" let a loopback slip past the checks above, so any host whose
	// shape looks like an address is parsed as one.
	if ip, ok := parseNumericHost(host); ok {
		return targetIPAllowed(ip)
	}
	if strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") || strings.Contains(host, "..") {
		return false
	}
	for _, r := range host {
		if r != '-' && r != '.' && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return false
		}
	}
	lower := strings.ToLower(host)
	if lower == "localhost" || strings.HasSuffix(lower, ".localhost") {
		return false
	}
	return true
}

// parseNumericHost parses the inet_aton spellings net.ParseIP rejects: a single
// integer, hex ("0x…") and octal ("0…") components, and 1–4 dotted parts.
// ok is true only when the whole string is numeric, so a real hostname (which
// contains letters) returns false.
func parseNumericHost(host string) (net.IP, bool) { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	parts := strings.Split(host, ".")
	if len(parts) < 1 || len(parts) > 4 {
		return nil, false
	}
	values := make([]uint64, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			return nil, false
		}
		v, err := strconv.ParseUint(part, 0, 64)
		if err != nil {
			return nil, false
		}
		values = append(values, v)
	}
	var addr uint64
	switch len(values) {
	case 1:
		addr = values[0]
	case 2:
		if values[0] > 0xff || values[1] > 0xffffff {
			return nil, false
		}
		addr = values[0]<<24 | values[1]
	case 3:
		if values[0] > 0xff || values[1] > 0xff || values[2] > 0xffff {
			return nil, false
		}
		addr = values[0]<<24 | values[1]<<16 | values[2]
	case 4:
		for _, v := range values {
			if v > 0xff {
				return nil, false
			}
		}
		addr = values[0]<<24 | values[1]<<16 | values[2]<<8 | values[3]
	}
	if addr > 0xffffffff {
		return nil, false
	}
	return net.IPv4(byte(addr>>24), byte(addr>>16), byte(addr>>8), byte(addr)), true
}

// targetIPAllowed is the IP-level half of validTargetHost.
func targetIPAllowed(ip net.IP) bool {
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsUnspecified() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return false
	}
	return true
}

func hashCredential(credential string) string {
	sum := sha256.Sum256([]byte(credential))
	return hex.EncodeToString(sum[:])
}

func AuthenticateDevice(credential string) (Device, error) {
	if len(credential) != 64 {
		return Device{}, ErrNotFound
	}
	var d Device
	var caps string
	var revoked int
	err := store.ReadDB().QueryRow(`SELECT id, network_id, name, kind, platform, capabilities, generation, revoked
		FROM connection_devices WHERE credential_hash = ?`, hashCredential(credential)).
		Scan(&d.ID, &d.NetworkID, &d.Name, &d.Kind, &d.Platform, &caps, &d.Generation, &revoked)
	if errors.Is(err, sql.ErrNoRows) || revoked != 0 {
		return Device{}, ErrNotFound
	}
	if err != nil {
		return Device{}, fmt.Errorf("authenticate device: %w", err)
	}
	d.Capabilities, err = unmarshalCapabilities(caps)
	if err != nil {
		return Device{}, err
	}
	return d, nil
}

func RevokeDevice(deviceID string) error {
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
		if c == "" || len(c) > 64 || seen[c] {
			return "", ErrInvalid
		}
		seen[c] = true
	}
	// The capability set is a closed list. tcp_stream is the data-plane
	// capability (the device can dial a registered service and relay bytes);
	// serial is the device's own UART (a serial line plugged into it). A device
	// without the matching capability cannot have that kind of service
	// registered on it (RegisterService checks).
	for _, c := range caps {
		if c != "lan_scan" && c != "tcp_probe" && c != "tcp_stream" && c != "serial" {
			return "", ErrInvalid
		}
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

// ConnectionEvent is one audited connection-manager action: a device probe, a
// device scan, a pairing, a revocation, or a command-channel connect/disconnect.
// It records who asked, which device and service were involved, whether it
// succeeded, and a short detail (a reason or a count) — never the payload of
// any transfer, because none is stored.
type ConnectionEvent struct {
	ID        int64  `json:"id"`
	ProjectID int64  `json:"project_id"`
	DeviceID  string `json:"device_id,omitempty"`
	ServiceID string `json:"service_id,omitempty"`
	Action    string `json:"action"`
	Actor     string `json:"actor,omitempty"`
	OK        bool   `json:"ok"`
	Detail    string `json:"detail,omitempty"`
	CreatedAt string `json:"created_at"`
}

// connectionEventActions is the closed set of audited actions. Anything else
// is rejected rather than stored (an unknown action would show up in the
// panel's filter with no label).
var connectionEventActions = map[string]bool{
	"probe":      true,
	"scan":       true,
	"pair":       true,
	"revoke":     true,
	"connect":    true,
	"disconnect": true,
	"stream":     true,
}

// RecordConnectionEvent appends one audit row. It is best-effort: a failure to
// write the audit log must never fail the action it describes, so callers log
// and ignore the error.
func RecordConnectionEvent(ev ConnectionEvent) error {
	if !connectionEventActions[ev.Action] {
		return ErrInvalid
	}
	// Truncate by runes, not bytes: a byte slice in the middle of a multi-byte
	// character leaves invalid UTF-8 in the audit table (and the detail is
	// usually Chinese, 3 bytes per character).
	if runes := []rune(ev.Detail); len(runes) > 500 {
		ev.Detail = string(runes[:500])
	}
	detail := ev.Detail
	_, err := store.WriteExec(`INSERT INTO device_connection_events
		(project_id, device_id, service_id, action, actor, ok, detail)
		VALUES(?, ?, ?, ?, ?, ?, ?)`,
		ev.ProjectID, ev.DeviceID, ev.ServiceID, ev.Action, ev.Actor, boolToInt(ev.OK), detail)
	if err != nil {
		return fmt.Errorf("record connection event: %w", err)
	}
	return nil
}

// ListConnectionEvents returns the most recent audit rows (newest first),
// optionally filtered to one project. limit is clamped to 1..200.
func ListConnectionEvents(projectID int64, limit int) ([]ConnectionEvent, error) {
	return ListConnectionEventsFor(projectID, "", limit)
}

// ListConnectionEventsFor is ListConnectionEvents narrowed to one device when
// deviceID is non-empty. The panel's per-device "recent activity" uses it, and
// the API exposes it as ?device_id=….
func ListConnectionEventsFor(projectID int64, deviceID string, limit int) ([]ConnectionEvent, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	// A project sees its own rows plus the installation-wide ones (project_id=0).
	// The filter is written WITHOUT the "? = 0 means no filter" shortcut: with
	// projectID == 0 that shortcut matched every row, so a caller with a zero
	// project id (a global-scope request) would have read every project's audit
	// log. projectID 0 now means "installation-wide rows only".
	rows, err := store.ReadDB().Query(`SELECT id, project_id, device_id, service_id, action, actor, ok,
		COALESCE(detail, ''), created_at
		FROM device_connection_events
		WHERE (project_id = ? OR project_id = 0)
		  AND (? = '' OR device_id = ?)
		ORDER BY id DESC LIMIT ?`, projectID, deviceID, deviceID, limit)
	if err != nil {
		return nil, fmt.Errorf("list connection events: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []ConnectionEvent{}
	for rows.Next() {
		var ev ConnectionEvent
		var ok int
		var created any
		if err := rows.Scan(&ev.ID, &ev.ProjectID, &ev.DeviceID, &ev.ServiceID, &ev.Action, &ev.Actor, &ok, &ev.Detail, &created); err != nil {
			return nil, fmt.Errorf("scan connection event: %w", err)
		}
		ev.OK = ok != 0
		ev.CreatedAt = formatEventTime(created)
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate connection events: %w", err)
	}
	return out, nil
}

// ConnectionEventRetentionDays is how long an audit row is kept. The audit log
// is metadata only (never connection contents), who/which/when/outcome, so a
// year is a reasonable window: long enough to answer "who reached that box
// last spring", short enough that an always-on install does not grow forever.
const ConnectionEventRetentionDays = 365

// PruneConnectionEvents deletes audit rows older than the retention window and
// returns how many went. Rows newer than the window are untouched regardless
// of count — an audit log is not a rolling buffer; the cap only removes what
// has aged out.
//
// The cutoff is computed by SQLite's own datetime(), not formatted in Go: the
// column's stored text is `YYYY-MM-DDTHH:MM:SSZ` (RFC3339, what formatEventTime
// reads) while SQLite's datetime() yields `YYYY-MM-DD HH:MM:SS` — comparing
// the two forms as strings sorts 'T' (0x54) after ' ' (0x20), which would make
// a whole day's rows unprunable until they aged an extra day. Comparing on one
// side keeps the boundary exact.
//
// A zero or negative retentionDays falls back to ConnectionEventRetentionDays.
func PruneConnectionEvents(retentionDays int) (int64, error) {
	if retentionDays <= 0 {
		retentionDays = ConnectionEventRetentionDays
	}
	res, err := store.WriteExec(
		`DELETE FROM device_connection_events
		 WHERE datetime(replace(created_at, 'T', ' ')) < datetime('now', ?)`,
		fmt.Sprintf("-%d days", retentionDays))
	if err != nil {
		return 0, fmt.Errorf("prune connection events: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count pruned connection events: %w", err)
	}
	return n, nil
}

// formatEventTime renders the driver's timestamp (time.Time for modernc
// sqlite, string for text columns) as RFC3339 text.
func formatEventTime(v any) string {
	switch t := v.(type) {
	case time.Time:
		return t.UTC().Format(time.RFC3339)
	case string:
		return t
	case []byte:
		return string(t)
	default:
		return ""
	}
}
