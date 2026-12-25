package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/netip"
	"strconv"
	"strings"

	"github.com/marrow-nsot/marrow/pkg/reconciler"
)

const (
	kindSite               = "net.dcim.Site"
	kindRack               = "net.dcim.Rack"
	kindDevice             = "net.dcim.Device"
	kindInterface          = "net.dcim.Interface"
	kindRackUnitAllocation = "net.dcim.RackUnitAllocation"
	kindVRF                = "net.ipam.VRF"
	kindPrefix             = "net.ipam.Prefix"
	kindIPAddress          = "net.ipam.IPAddress"
)

// DeterministicEntityID derives a stable RFC 9562 v5-style UUID from a NetBox model and integer primary key.
func DeterministicEntityID(model string, netboxID int64) string {
	sum := sha256.Sum256([]byte("marrow.netbox/v1\x00" + model + ":" + strconv.FormatInt(netboxID, 10)))
	var u [16]byte
	copy(u[:], sum[:16])
	u[6] = (u[6] & 0x0f) | 0x50
	u[8] = (u[8] & 0x0f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", u[0:4], u[4:6], u[6:8], u[8:10], u[10:16])
}

func canonicalNetBoxModel(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "site", "dcim.site", "sites":
		return "site", nil
	case "rack", "dcim.rack", "racks":
		return "rack", nil
	case "device", "dcim.device", "devices":
		return "device", nil
	case "interface", "dcim.interface", "interfaces":
		return "interface", nil
	case "vrf", "ipam.vrf", "vrfs":
		return "vrf", nil
	case "prefix", "ipam.prefix", "prefixes":
		return "prefix", nil
	case "ipaddress", "ipam.ipaddress", "ip-address", "ip_address", "ip-addresses":
		return "ipaddress", nil
	default:
		return "", fmt.Errorf("unsupported netbox model %q", raw)
	}
}

// MapNetBoxObject maps one NetBox v4 REST or webhook JSON record into Marrow IngestEntity mutations.
func MapNetBoxObject(model, op string, raw map[string]any) ([]reconciler.IngestEntity, error) {
	if op != "create" && op != "update" && op != "delete" {
		return nil, fmt.Errorf("invalid ingest op %q", op)
	}
	canon, err := canonicalNetBoxModel(model)
	if err != nil {
		return nil, err
	}
	id, ok := extractInt64(raw, "id")
	if !ok || id <= 0 {
		return nil, fmt.Errorf("netbox %s record requires positive integer id", canon)
	}
	switch canon {
	case "site":
		return mapSite(op, id, raw)
	case "rack":
		return mapRack(op, id, raw)
	case "device":
		return mapDevice(op, id, raw)
	case "interface":
		return mapInterface(op, id, raw)
	case "vrf":
		return mapVRF(op, id, raw)
	case "prefix":
		return mapPrefix(op, id, raw)
	default:
		return mapIPAddress(op, id, raw)
	}
}

func delEnts(kind, eid string, dual bool) []reconciler.IngestEntity {
	out := []reconciler.IngestEntity{{Op: "delete", KindID: kind, EntityID: eid, Plane: "intended"}}
	if dual {
		out = append(out, reconciler.IngestEntity{Op: "delete", KindID: kind, EntityID: eid, Plane: "observed"})
	}
	return out
}

func mapSite(op string, id int64, raw map[string]any) ([]reconciler.IngestEntity, error) {
	eid := DeterministicEntityID("site", id)
	if op == "delete" {
		return delEnts(kindSite, eid, false), nil
	}
	slug := firstNonEmpty(extractSlug(raw["slug"]), extractSlug(raw["name"]))
	if slug == "" {
		return nil, fmt.Errorf("netbox site %d missing slug", id)
	}
	region := firstNonEmpty(extractSlug(raw["region"]), "global")
	facility := firstNonEmpty(extractStr(raw, "facility"), extractStr(raw, "facility_code"), strings.ToUpper(slug))
	status := mapEnum(extractSlug(raw["status"]), "active", map[string]string{
		"planned": "planned", "staging": "planned", "retired": "retired", "decommissioning": "retired",
	})
	return []reconciler.IngestEntity{{
		Op: op, KindID: kindSite, EntityID: eid, Plane: "intended",
		Fields: map[string]any{
			"slug": truncateStr(slug, 64), "region": truncateStr(region, 64),
			"facility_code": truncateStr(facility, 32), "status": status,
		},
	}}, nil
}

func mapRack(op string, id int64, raw map[string]any) ([]reconciler.IngestEntity, error) {
	eid := DeterministicEntityID("rack", id)
	if op == "delete" {
		return delEnts(kindRack, eid, true), nil
	}
	siteID, ok := extractRefID(raw, "site", "site_id")
	name := extractStr(raw, "name")
	if !ok || siteID <= 0 || name == "" {
		return nil, fmt.Errorf("netbox rack %d requires site.id and name", id)
	}
	uHeight := clampInt64(intOrDefault(raw, "u_height", 42), 1, 60)
	budget := intOrDefault(raw, "power_budget_watts", 0)
	if budget <= 0 {
		budget = intOrDefault(raw, "max_weight", 12000)
	}
	budget = clampInt64(budget, 100, 100000)
	out := []reconciler.IngestEntity{{
		Op: op, KindID: kindRack, EntityID: eid, Plane: "intended",
		Fields: map[string]any{
			"site_id": DeterministicEntityID("site", siteID), "name": truncateStr(name, 64),
			"u_height": int(uHeight), "power_budget_watts": int(budget),
		},
	}}
	if measured, has := extractInt64(raw, "measured_watts"); has {
		out = append(out, reconciler.IngestEntity{
			Op: op, KindID: kindRack, EntityID: eid, Plane: "observed",
			Fields: map[string]any{"measured_watts": int(measured)},
		})
	}
	return out, nil
}

func mapDevice(op string, id int64, raw map[string]any) ([]reconciler.IngestEntity, error) {
	devID, ruID := DeterministicEntityID("device", id), DeterministicEntityID("rack_unit", id)
	pos, _ := extractInt64(raw, "position")
	if op == "delete" {
		var out []reconciler.IngestEntity
		if pos > 0 {
			out = append(out, delEnts(kindRackUnitAllocation, ruID, false)...)
		}
		return append(out, delEnts(kindDevice, devID, true)...), nil
	}
	rackNetBoxID, ok := extractRefID(raw, "rack", "rack_id")
	hostname := firstNonEmpty(extractStr(raw, "name"), extractStr(raw, "hostname"))
	if !ok || rackNetBoxID <= 0 || hostname == "" {
		return nil, fmt.Errorf("netbox device %d requires rack.id and name", id)
	}
	role := mapEnum(firstNonEmpty(extractSlug(raw["role"]), extractSlug(raw["device_role"])), "leaf", map[string]string{
		"spine": "spine", "border": "border", "server": "server",
	})
	adminState := mapEnum(extractSlug(raw["status"]), "active", map[string]string{
		"maintenance": "maintenance", "planned": "maintenance", "staged": "maintenance", "offline": "maintenance",
		"drained": "drained", "decommissioning": "drained", "inventory": "drained", "failed": "drained",
	})
	allocWatts, hasW := extractInt64(raw, "allocated_watts")
	if !hasW {
		allocWatts = 450
	}
	rackUUID := DeterministicEntityID("rack", rackNetBoxID)
	out := []reconciler.IngestEntity{{
		Op: op, KindID: kindDevice, EntityID: devID, Plane: "intended",
		Fields: map[string]any{
			"rack_id": rackUUID, "hostname": truncateStr(hostname, 128), "role": role,
			"admin_state": adminState, "allocated_watts": int(clampInt64(allocWatts, 0, 20000)),
		},
	}}
	obs := map[string]any{}
	if oper := mapEnum(extractSlug(raw["oper_status"]), "", map[string]string{"up": "up", "down": "down", "degraded": "degraded"}); oper != "" {
		obs["oper_status"] = oper
	}
	if serial := firstNonEmpty(extractStr(raw, "serial"), extractStr(raw, "serial_number")); serial != "" {
		obs["serial_number"] = truncateStr(serial, 64)
	}
	if len(obs) > 0 {
		out = append(out, reconciler.IngestEntity{Op: op, KindID: kindDevice, EntityID: devID, Plane: "observed", Fields: obs})
	}
	if pos > 0 {
		uHeight := intOrDefault(raw, "u_height", 0)
		if uHeight <= 0 {
			if dt, isMap := raw["device_type"].(map[string]any); isMap {
				uHeight = intOrDefault(dt, "u_height", 1)
			}
		}
		if uHeight < 1 {
			uHeight = 1
		}
		face := mapEnum(extractSlug(raw["face"]), "front", map[string]string{"rear": "rear"})
		out = append(out, reconciler.IngestEntity{
			Op: op, KindID: kindRackUnitAllocation, EntityID: ruID, Plane: "intended",
			Fields: map[string]any{
				"rack_id": rackUUID, "device_id": devID, "face": face,
				"u_span": fmt.Sprintf("[%d,%d)", pos, pos+uHeight),
			},
		})
	}
	return out, nil
}

func mapInterface(op string, id int64, raw map[string]any) ([]reconciler.IngestEntity, error) {
	eid := DeterministicEntityID("interface", id)
	if op == "delete" {
		return delEnts(kindInterface, eid, true), nil
	}
	devNetBoxID, ok := extractRefID(raw, "device", "device_id")
	name := extractStr(raw, "name")
	if !ok || devNetBoxID <= 0 || name == "" {
		return nil, fmt.Errorf("netbox interface %d requires device.id and name", id)
	}
	speedMbps := intOrDefault(raw, "speed_mbps", 0)
	if speedMbps <= 0 {
		if kbps := intOrDefault(raw, "speed_kbps", intOrDefault(raw, "speed", 0)); kbps > 0 {
			speedMbps = kbps / 1000
		} else {
			speedMbps = 25000
		}
	}
	mtu := clampInt64(intOrDefault(raw, "mtu", 9000), 1280, 9216)
	enabled := true
	if b, has := extractBool(raw, "enabled"); has {
		enabled = b
	} else if b, has := extractBool(raw, "admin_enabled"); has {
		enabled = b
	}
	out := []reconciler.IngestEntity{{
		Op: op, KindID: kindInterface, EntityID: eid, Plane: "intended",
		Fields: map[string]any{
			"device_id": DeterministicEntityID("device", devNetBoxID), "name": truncateStr(name, 64),
			"speed_mbps": int(clampInt64(speedMbps, 100, 800000)), "mtu": int(mtu), "admin_enabled": enabled,
		},
	}}
	obs := map[string]any{}
	if obsMTU, has := extractInt64(raw, "observed_mtu"); has && obsMTU > 0 {
		obs["mtu"] = int(obsMTU)
	}
	if operUp, has := extractBool(raw, "oper_up"); has {
		obs["oper_up"] = operUp
	}
	if len(obs) > 0 {
		out = append(out, reconciler.IngestEntity{Op: op, KindID: kindInterface, EntityID: eid, Plane: "observed", Fields: obs})
	}
	return out, nil
}

func mapVRF(op string, id int64, raw map[string]any) ([]reconciler.IngestEntity, error) {
	eid := DeterministicEntityID("vrf", id)
	if op == "delete" {
		return delEnts(kindVRF, eid, false), nil
	}
	name := extractStr(raw, "name")
	if name == "" {
		return nil, fmt.Errorf("netbox vrf %d missing name", id)
	}
	rd := firstNonEmpty(extractStr(raw, "rd"), fmt.Sprintf("0:%d", id))
	enforceUnique := true
	if b, has := extractBool(raw, "enforce_unique"); has {
		enforceUnique = b
	}
	fields := map[string]any{"name": truncateStr(name, 64), "rd": truncateStr(rd, 32), "enforce_unique": enforceUnique}
	if desc := extractStr(raw, "description"); desc != "" {
		fields["description"] = truncateStr(desc, 256)
	}
	return []reconciler.IngestEntity{{Op: op, KindID: kindVRF, EntityID: eid, Plane: "intended", Fields: fields}}, nil
}

func mapPrefix(op string, id int64, raw map[string]any) ([]reconciler.IngestEntity, error) {
	eid := DeterministicEntityID("prefix", id)
	if op == "delete" {
		return delEnts(kindPrefix, eid, false), nil
	}
	vrfNetBoxID, ok := extractRefID(raw, "vrf", "vrf_id")
	cidr := firstNonEmpty(extractStr(raw, "prefix"), extractStr(raw, "cidr"))
	if !ok || vrfNetBoxID <= 0 || cidr == "" {
		return nil, fmt.Errorf("netbox prefix %d requires vrf.id and prefix", id)
	}
	rawStatus, rawRole := extractSlug(raw["status"]), extractSlug(raw["role"])
	isPool, _ := extractBool(raw, "is_pool")
	defRole := "leaf"
	if strings.EqualFold(rawStatus, "container") || isPool {
		defRole = "container"
	}
	role := mapEnum(rawRole, defRole, map[string]string{"aggregate": "aggregate", "container": "container", "leaf": "leaf"})
	status := mapEnum(rawStatus, "active", map[string]string{"reserved": "reserved", "deprecated": "deprecated"})
	fields := map[string]any{"vrf_id": DeterministicEntityID("vrf", vrfNetBoxID), "cidr": cidr, "role": role, "status": status}
	if siteID, hasSite := extractRefID(raw, "site", "site_id"); hasSite && siteID > 0 {
		fields["site_id"] = DeterministicEntityID("site", siteID)
	} else if strings.EqualFold(extractStr(raw, "scope_type"), "dcim.site") {
		if scopeID, hasScope := extractRefID(raw, "scope", "scope_id"); hasScope && scopeID > 0 {
			fields["site_id"] = DeterministicEntityID("site", scopeID)
		}
	}
	if desc := extractStr(raw, "description"); desc != "" {
		fields["description"] = truncateStr(desc, 256)
	}
	return []reconciler.IngestEntity{{Op: op, KindID: kindPrefix, EntityID: eid, Plane: "intended", Fields: fields}}, nil
}

func mapIPAddress(op string, id int64, raw map[string]any) ([]reconciler.IngestEntity, error) {
	eid := DeterministicEntityID("ipaddress", id)
	if op == "delete" {
		return delEnts(kindIPAddress, eid, true), nil
	}
	vrfNetBoxID, ok := extractRefID(raw, "vrf", "vrf_id")
	addr := extractStr(raw, "address")
	if !ok || vrfNetBoxID <= 0 || addr == "" {
		return nil, fmt.Errorf("netbox ipaddress %d requires vrf.id and address", id)
	}
	if pfx, pErr := netip.ParsePrefix(addr); pErr == nil {
		addr = netip.PrefixFrom(pfx.Addr(), pfx.Addr().BitLen()).String()
	} else if ip, ipErr := netip.ParseAddr(addr); ipErr == nil {
		addr = netip.PrefixFrom(ip, ip.BitLen()).String()
	}
	status := mapEnum(extractSlug(raw["status"]), "active", map[string]string{"reserved": "reserved", "dhcp": "dhcp"})
	fields := map[string]any{"vrf_id": DeterministicEntityID("vrf", vrfNetBoxID), "address": addr, "status": status}
	objType := strings.ToLower(extractStr(raw, "assigned_object_type"))
	if ifaceID, hasIface := extractRefID(raw, "assigned_object", "assigned_object_id", "interface", "interface_id"); hasIface && ifaceID > 0 && (objType == "" || objType == "dcim.interface") {
		fields["interface_id"] = DeterministicEntityID("interface", ifaceID)
	}
	out := []reconciler.IngestEntity{{Op: op, KindID: kindIPAddress, EntityID: eid, Plane: "intended", Fields: fields}}
	if mac := extractStr(raw, "arp_mac"); mac != "" {
		out = append(out, reconciler.IngestEntity{Op: op, KindID: kindIPAddress, EntityID: eid, Plane: "observed", Fields: map[string]any{"arp_mac": truncateStr(mac, 32)}})
	}
	return out, nil
}

func extractRefID(raw map[string]any, keys ...string) (int64, bool) {
	for _, k := range keys {
		val, exists := raw[k]
		if !exists || val == nil {
			continue
		}
		if m, isMap := val.(map[string]any); isMap {
			if id, ok := extractInt64(m, "id"); ok {
				return id, true
			}
			continue
		}
		if id, ok := anyToInt64(val); ok {
			return id, true
		}
	}
	return 0, false
}

func extractStr(raw map[string]any, key string) string {
	if s, ok := raw[key].(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func extractSlug(v any) string {
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	if m, ok := v.(map[string]any); ok {
		return firstNonEmpty(extractStr(m, "slug"), extractStr(m, "value"), extractStr(m, "name"))
	}
	return ""
}

func extractInt64(raw map[string]any, key string) (int64, bool) {
	v, ok := raw[key]
	if !ok || v == nil {
		return 0, false
	}
	return anyToInt64(v)
}

func intOrDefault(raw map[string]any, key string, def int64) int64 {
	if n, ok := extractInt64(raw, key); ok && n > 0 {
		return n
	}
	return def
}

func anyToInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case int:
		return int64(x), true
	case int32:
		return int64(x), true
	case int64:
		return x, true
	case float64:
		return int64(x), true
	case json.Number:
		n, err := x.Int64()
		return n, err == nil
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return n, err == nil
	default:
		return 0, false
	}
}

func extractBool(raw map[string]any, key string) (bool, bool) {
	b, ok := raw[key].(bool)
	return b, ok
}

func firstNonEmpty(vals ...string) string {
	for _, s := range vals {
		if s != "" {
			return s
		}
	}
	return ""
}

func mapEnum(val, def string, table map[string]string) string {
	if mapped, ok := table[strings.ToLower(strings.TrimSpace(val))]; ok {
		return mapped
	}
	return def
}

func clampInt64(v, lo, hi int64) int64 {
	return min(max(v, lo), hi)
}

func truncateStr(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen]
}
