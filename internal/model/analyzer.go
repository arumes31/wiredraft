package model

import (
	"context"
	"fmt"
	"slices"
)

// Issue describes a link-level configuration problem.
type Issue struct {
	Kind     string `json:"kind"`
	LinkID   string `json:"linkId,omitempty"`
	GroupID  string `json:"groupId,omitempty"`
	Message  string `json:"message"`
	Severity string `json:"severity"`
}

// Loop describes a switching cycle for one VLAN.
type Loop struct {
	VLANID    int      `json:"vlanId"`
	DeviceIDs []string `json:"deviceIds"`
	LinkIDs   []string `json:"linkIds"`
}

// Analysis contains validation findings computed from a topology snapshot.
type Analysis struct {
	Issues []Issue       `json:"issues"`
	Loops  []Loop        `json:"loops"`
	STP    []STPInstance `json:"stp"`
}

// maxVLANDropIssues bounds tagged_vlan_drop issues: every link can otherwise
// report one per VLAN in each direction.
const maxVLANDropIssues = 10000

// Analyze compares port VLAN configuration and detects VLAN-specific cycles.
func Analyze(topology Topology) Analysis {
	analysis, _ := AnalyzeContext(context.Background(), topology)
	return analysis
}

// AnalyzeContext is Analyze with cancellation checked between VLAN
// simulations, so abandoned or timed-out requests stop consuming CPU.
func AnalyzeContext(ctx context.Context, topology Topology) (Analysis, error) {
	ports := make(map[string]Port)
	for _, device := range topology.Devices {
		for _, port := range device.Ports {
			ports[port.ID] = port
		}
	}
	issues := []Issue{}
	dropsOmitted := false
	forwarded, _ := forwardingLinks(topology, ports)
	for _, link := range forwarded {
		source := ports[link.SourcePortID]
		target := ports[link.TargetPortID]
		if source.NativeVLAN > 0 && target.NativeVLAN > 0 && source.NativeVLAN != target.NativeVLAN {
			issues = append(issues, Issue{
				Kind:     "native_vlan_mismatch",
				LinkID:   link.ID,
				Message:  fmt.Sprintf("native VLAN %d meets VLAN %d", source.NativeVLAN, target.NativeVLAN),
				Severity: "warning",
			})
		}
		for _, vlanID := range missingVLANs(source.AllowedVLANs, target) {
			if len(issues) >= maxVLANDropIssues {
				dropsOmitted = true
				break
			}
			issues = append(issues, Issue{
				Kind:     "tagged_vlan_drop",
				LinkID:   link.ID,
				Message:  fmt.Sprintf("target drops tagged VLAN %d", vlanID),
				Severity: "warning",
			})
		}
		for _, vlanID := range missingVLANs(target.AllowedVLANs, source) {
			if len(issues) >= maxVLANDropIssues {
				dropsOmitted = true
				break
			}
			issues = append(issues, Issue{
				Kind:     "tagged_vlan_drop",
				LinkID:   link.ID,
				Message:  fmt.Sprintf("source drops tagged VLAN %d", vlanID),
				Severity: "warning",
			})
		}
	}
	// A capped analysis must not read as a clean one.
	if dropsOmitted {
		issues = append(issues, Issue{
			Kind: "analysis_truncated", Severity: "warning",
			Message: fmt.Sprintf("only the first %d VLAN alerts are listed; more tagged VLAN drops exist", maxVLANDropIssues),
		})
	}
	issues = append(issues, analyzeLinkGroups(topology, ports)...)
	stp, omitted, err := simulateSTP(ctx, topology, ports)
	if err != nil {
		return Analysis{}, err
	}
	if omitted {
		issues = append(issues, Issue{
			Kind: "analysis_truncated", Severity: "warning",
			Message: "the map is too large to simulate every VLAN; loops in the omitted VLANs are not reported",
		})
	}
	loops := append(loopsFromSTP(stp), selfLoops(topology, forwarded, ports)...)
	return Analysis{Issues: issues, Loops: loops, STP: stp}, nil
}

// loopsFromSTP reports, per domain with a blocked port, the links held out of
// forwarding and the devices on the cycles they close: the tree paths from
// both ends of each blocked edge up to where they meet.
func loopsFromSTP(instances []STPInstance) []Loop {
	loops := []Loop{}
	for _, instance := range instances {
		linkIDs := []string{}
		cycleBridges := map[string]struct{}{}
		pathByBridge := make(map[string][]string, len(instance.Paths))
		for _, path := range instance.Paths {
			pathByBridge[path.BridgeID] = path.BridgeIDs
		}
		for _, port := range instance.Ports {
			if port.Role != STPRoleBlocked {
				continue
			}
			linkIDs = append(linkIDs, port.LinkID)
			for _, bridgeID := range stpCycleBridges(port.LogicalBridgeID, port.PeerBridgeID, pathByBridge) {
				cycleBridges[bridgeID] = struct{}{}
			}
		}
		if len(linkIDs) == 0 {
			continue
		}
		deviceIDs := []string{}
		for _, bridge := range instance.Bridges {
			if _, onCycle := cycleBridges[bridge.BridgeID]; onCycle {
				deviceIDs = append(deviceIDs, bridge.DeviceIDs...)
			}
		}
		slices.Sort(linkIDs)
		linkIDs = slices.Compact(linkIDs)
		slices.Sort(deviceIDs)
		deviceIDs = slices.Compact(deviceIDs)
		loops = append(loops, Loop{VLANID: instance.VLANID, DeviceIDs: deviceIDs, LinkIDs: linkIDs})
	}
	return loops
}

// stpCycleBridges returns the bridges on the cycle a blocked edge closes. When
// a root path was truncated it falls back to the two bridges of the edge.
func stpCycleBridges(left, right string, pathByBridge map[string][]string) []string {
	leftPath, leftOK := pathByBridge[left]
	rightPath, rightOK := pathByBridge[right]
	if !leftOK || !rightOK {
		return []string{left, right}
	}
	onRight := make(map[string]int, len(rightPath))
	for index, bridgeID := range rightPath {
		onRight[bridgeID] = index
	}
	cycle := []string{}
	for _, bridgeID := range leftPath {
		cycle = append(cycle, bridgeID)
		if meet, shared := onRight[bridgeID]; shared {
			return append(cycle, rightPath[:meet]...)
		}
	}
	return append(cycle, rightPath...)
}

// selfLoops reports cables, direct or patched through panels, that connect
// two ports of the same switch: the switch floods its own frames back to
// itself, which the per-bridge STP graph cannot represent as an edge.
func selfLoops(topology Topology, forwarded []Link, ports map[string]Port) []Loop {
	bridgeByDevice, _ := stpLogicalBridges(topology)
	linksByVLAN := map[int][]string{}
	devicesByVLAN := map[int][]string{}
	for _, link := range forwarded {
		if link.SourceDeviceID != link.TargetDeviceID {
			continue
		}
		if _, isBridge := bridgeByDevice[link.SourceDeviceID]; !isBridge {
			continue
		}
		for _, vlan := range topology.VLANs {
			if slices.Contains(link.VLANIDs, vlan.ID) &&
				portCarriesVLAN(ports[link.SourcePortID], vlan.ID) && portCarriesVLAN(ports[link.TargetPortID], vlan.ID) {
				linksByVLAN[vlan.ID] = append(linksByVLAN[vlan.ID], link.ID)
				devicesByVLAN[vlan.ID] = append(devicesByVLAN[vlan.ID], link.SourceDeviceID)
			}
		}
	}
	loops := []Loop{}
	for _, vlan := range topology.VLANs {
		linkIDs, deviceIDs := linksByVLAN[vlan.ID], devicesByVLAN[vlan.ID]
		if len(linkIDs) == 0 {
			continue
		}
		slices.Sort(linkIDs)
		slices.Sort(deviceIDs)
		loops = append(loops, Loop{VLANID: vlan.ID, DeviceIDs: slices.Compact(deviceIDs), LinkIDs: slices.Compact(linkIDs)})
	}
	return loops
}

func analyzeLinkGroups(topology Topology, ports map[string]Port) []Issue {
	links := make(map[string]Link, len(topology.Links))
	for _, link := range topology.Links {
		links[link.ID] = link
	}
	// Aggregation checks compare the active devices at both ends, so cables
	// patched through panels count as the one link they form.
	forwarded, chains := forwardingLinks(topology, ports)
	forwarding := make(map[string]Link, len(topology.Links))
	for _, link := range forwarded {
		forwarding[link.ID] = link
		for _, memberID := range chains[link.ID] {
			forwarding[memberID] = link
		}
	}
	issues := []Issue{}
	logicalDevices := logicalDeviceIDs(topology)
	for _, group := range topology.LinkGroups {
		members := make([]Link, 0, len(group.LinkIDs))
		endToEnd := make([]Link, 0, len(group.LinkIDs))
		seen := make(map[string]struct{}, len(group.LinkIDs))
		for _, linkID := range group.LinkIDs {
			members = append(members, links[linkID])
			link, exists := forwarding[linkID]
			if !exists {
				link = links[linkID] // a run that dead-ends on a panel
			}
			if _, duplicate := seen[link.ID]; !duplicate {
				seen[link.ID] = struct{}{}
				endToEnd = append(endToEnd, link)
			}
		}
		firstLinkID := group.LinkIDs[0]
		switch group.Mode {
		case LinkGroupModeTrunk:
			baseline := members[0].VLANIDs
			for _, link := range members[1:] {
				if !slices.Equal(baseline, link.VLANIDs) {
					issues = append(issues, linkGroupIssue(
						group,
						firstLinkID,
						"trunk_vlan_mismatch",
						"trunk members carry different VLAN sets",
					))
					break
				}
			}
		case LinkGroupModeLACP:
			if !sameLogicalDevicePair(endToEnd, logicalDevices) {
				issues = append(issues, linkGroupIssue(
					group,
					firstLinkID,
					"lacp_device_pair_mismatch",
					"LACP members do not connect the same device pair",
				))
			}
			issues = append(issues, aggregationMediaIssues(group, firstLinkID, members, endToEnd, ports)...)
		case LinkGroupModeMCLAG:
			if !hasMCLAGShape(endToEnd, logicalDevices) {
				issues = append(issues, linkGroupIssue(
					group,
					firstLinkID,
					"mclag_topology_mismatch",
					"MC-LAG members must share one device while the peer side spans multiple devices",
				))
			}
			issues = append(issues, aggregationMediaIssues(group, firstLinkID, members, endToEnd, ports)...)
		case LinkGroupModeFailover:
			baseline := members[0].VLANIDs
			for _, link := range members[1:] {
				if !slices.Equal(baseline, link.VLANIDs) {
					issues = append(issues, linkGroupIssue(
						group,
						firstLinkID,
						"failover_vlan_mismatch",
						"failover primary and backup links carry different VLAN sets",
					))
					break
				}
			}
		}
	}
	return issues
}

func logicalDeviceIDs(topology Topology) map[string]string {
	logical := make(map[string]string, len(topology.Devices))
	for _, device := range topology.Devices {
		logical[device.ID] = device.ID
	}
	for _, system := range topology.SwitchSystems {
		for _, deviceID := range system.DeviceIDs {
			logical[deviceID] = system.ID
		}
	}
	return logical
}

func sameLogicalDevicePair(links []Link, logicalDevices map[string]string) bool {
	left, right := orderedLogicalDevicePair(links[0], logicalDevices)
	for _, link := range links[1:] {
		currentLeft, currentRight := orderedLogicalDevicePair(link, logicalDevices)
		if currentLeft != left || currentRight != right {
			return false
		}
	}
	return true
}

func orderedLogicalDevicePair(link Link, logicalDevices map[string]string) (string, string) {
	left := logicalDevices[link.SourceDeviceID]
	right := logicalDevices[link.TargetDeviceID]
	if left < right {
		return left, right
	}
	return right, left
}

func hasMCLAGShape(links []Link, logicalDevices map[string]string) bool {
	if sameLogicalDevicePair(links, logicalDevices) && spansPhysicalPeer(links, logicalDevices) {
		return true
	}
	first := links[0]
	candidates := []string{first.SourceDeviceID, first.TargetDeviceID}
	for _, commonDeviceID := range candidates {
		peers := make(map[string]struct{}, len(links))
		valid := true
		for _, link := range links {
			switch commonDeviceID {
			case link.SourceDeviceID:
				peers[link.TargetDeviceID] = struct{}{}
			case link.TargetDeviceID:
				peers[link.SourceDeviceID] = struct{}{}
			default:
				valid = false
			}
		}
		if valid && len(peers) >= 2 {
			return true
		}
	}
	return false
}

func spansPhysicalPeer(links []Link, logicalDevices map[string]string) bool {
	physicalByLogical := make(map[string]map[string]struct{})
	for _, link := range links {
		for _, deviceID := range []string{link.SourceDeviceID, link.TargetDeviceID} {
			logicalID := logicalDevices[deviceID]
			if physicalByLogical[logicalID] == nil {
				physicalByLogical[logicalID] = make(map[string]struct{})
			}
			physicalByLogical[logicalID][deviceID] = struct{}{}
		}
	}
	for _, physicalIDs := range physicalByLogical {
		if len(physicalIDs) > 1 {
			return true
		}
	}
	return false
}

// aggregationMediaIssues compares cable media across every member cable, and
// port speed across the end-to-end links those cables form.
func aggregationMediaIssues(group LinkGroup, linkID string, cables, links []Link, ports map[string]Port) []Issue {
	issues := []Issue{}
	baselineCable := cables[0].CableType
	baselineSpeed := linkSpeed(links[0], ports)
	for _, cable := range cables[1:] {
		if cable.CableType != baselineCable {
			issues = append(issues, linkGroupIssue(
				group,
				linkID,
				"aggregation_media_mismatch",
				fmt.Sprintf("%s members use different cable media", group.Mode),
			))
			break
		}
	}
	for _, link := range links[1:] {
		if linkSpeed(link, ports) != baselineSpeed {
			issues = append(issues, linkGroupIssue(
				group,
				linkID,
				"aggregation_speed_mismatch",
				fmt.Sprintf("%s members have different port speeds", group.Mode),
			))
			break
		}
	}
	return issues
}

func linkSpeed(link Link, ports map[string]Port) int {
	return min(ports[link.SourcePortID].SpeedMbps, ports[link.TargetPortID].SpeedMbps)
}

func linkGroupIssue(group LinkGroup, linkID, kind, message string) Issue {
	return Issue{
		Kind:     kind,
		LinkID:   linkID,
		GroupID:  group.ID,
		Message:  message,
		Severity: "warning",
	}
}

// TracePath returns link IDs in the shortest VLAN-valid path between two ports.
func TracePath(topology Topology, sourcePortID, targetPortID string, vlanID int) ([]string, error) {
	ports := make(map[string]Port)
	categories := make(map[string]DeviceCategory)
	for _, device := range topology.Devices {
		categories[device.ID] = device.Category
		for _, port := range device.Ports {
			ports[port.ID] = port
		}
	}
	source, exists := ports[sourcePortID]
	if !exists {
		return nil, fmt.Errorf("source port does not exist")
	}
	target, exists := ports[targetPortID]
	if !exists {
		return nil, fmt.Errorf("target port does not exist")
	}
	if !portCarriesVLAN(source, vlanID) || !portCarriesVLAN(target, vlanID) {
		return nil, fmt.Errorf("endpoint does not carry vlan %d", vlanID)
	}
	sourceIsServer := categories[source.DeviceID] == DeviceCategoryServer
	targetIsServer := categories[target.DeviceID] == DeviceCategoryServer
	if source.DeviceID == target.DeviceID {
		if sourceIsServer && sourcePortID != targetPortID {
			return nil, fmt.Errorf("server ports do not forward vlan %d", vlanID)
		}
		return []string{}, nil
	}

	type edge struct {
		deviceID   string
		linkID     string
		fromPortID string
		toPortID   string
		backward   bool // crossed from the link's target to its source
	}
	adjacency := make(map[string][]edge)
	forwarded, members := forwardingLinks(topology, ports)
	for _, link := range forwarded {
		left := ports[link.SourcePortID]
		right := ports[link.TargetPortID]
		// Same rule as the STP simulation: the cable must list the VLAN.
		if !slices.Contains(link.VLANIDs, vlanID) || !portCarriesVLAN(left, vlanID) || !portCarriesVLAN(right, vlanID) {
			continue
		}
		adjacency[left.DeviceID] = append(adjacency[left.DeviceID], edge{
			deviceID: right.DeviceID, linkID: link.ID, fromPortID: left.ID, toPortID: right.ID,
		})
		adjacency[right.DeviceID] = append(adjacency[right.DeviceID], edge{
			deviceID: left.DeviceID, linkID: link.ID, fromPortID: right.ID, toPortID: left.ID, backward: true,
		})
	}
	// Each device records the link it was reached through, and the path is
	// rebuilt once at the target, so the search uses linear memory instead of
	// copying a growing path for every queued device.
	type arrival struct {
		previous string
		linkID   string
		backward bool
	}
	arrivals := map[string]arrival{}
	rebuild := func(last string, final edge) []string {
		hops := []arrival{{linkID: final.linkID, backward: final.backward}}
		for current := last; current != source.DeviceID; current = arrivals[current].previous {
			hops = append(hops, arrivals[current])
		}
		slices.Reverse(hops)
		// Expand patched hops back into every physical cable they cross, in
		// the order the trace travels through them.
		path := make([]string, 0, len(hops))
		for _, hop := range hops {
			chain, patched := members[hop.linkID]
			if !patched {
				path = append(path, hop.linkID)
				continue
			}
			start := len(path)
			path = append(path, chain...)
			if hop.backward {
				slices.Reverse(path[start:])
			}
		}
		return path
	}
	queue := []string{source.DeviceID}
	seen := map[string]struct{}{source.DeviceID: {}}
	for len(queue) > 0 {
		currentID := queue[0]
		queue = queue[1:]
		if currentID != source.DeviceID && categories[currentID] == DeviceCategoryServer {
			continue
		}
		for _, next := range adjacency[currentID] {
			leavesSourceServer := currentID == source.DeviceID && sourceIsServer
			if leavesSourceServer && next.fromPortID != sourcePortID {
				continue
			}
			entersTargetServer := next.deviceID == target.DeviceID && targetIsServer
			if entersTargetServer && next.toPortID != targetPortID {
				continue
			}
			if _, visited := seen[next.deviceID]; visited {
				continue
			}
			if next.deviceID == target.DeviceID {
				return rebuild(currentID, next), nil
			}
			seen[next.deviceID] = struct{}{}
			arrivals[next.deviceID] = arrival{previous: currentID, linkID: next.linkID, backward: next.backward}
			queue = append(queue, next.deviceID)
		}
	}
	return nil, fmt.Errorf("no path carries vlan %d", vlanID)
}

func missingVLANs(tagged []int, peer Port) []int {
	missing := []int{}
	if peer.Mode == PortModeUnconfigured {
		return append(missing, tagged...)
	}
	carried := make(map[int]struct{}, len(peer.AllowedVLANs))
	carried[peer.NativeVLAN] = struct{}{}
	for _, vlanID := range peer.AllowedVLANs {
		carried[vlanID] = struct{}{}
	}
	for _, vlanID := range tagged {
		if _, ok := carried[vlanID]; !ok {
			missing = append(missing, vlanID)
		}
	}
	return missing
}

func portCarriesVLAN(port Port, vlanID int) bool {
	if port.Mode == PortModeUnconfigured {
		return false
	}
	return port.NativeVLAN == vlanID || slices.Contains(port.AllowedVLANs, vlanID)
}
