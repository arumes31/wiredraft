package model

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
)

const (
	// STPRoleRoot identifies the root bridge's forwarding ports.
	STPRoleRoot = "Root"
	// STPRoleDesignated identifies a segment's selected forwarding port.
	STPRoleDesignated = "Designated"
	// STPRoleBlocked identifies a redundant port held out of forwarding.
	STPRoleBlocked = "Blocked"
	// STPStateForwarding allows data-plane traffic.
	STPStateForwarding = "forwarding"
	// STPStateBlocking prevents a forwarding loop.
	STPStateBlocking   = "blocking"
	defaultSTPPriority = 32768
	// maxSTPPathEntries bounds the bridge and link IDs materialized across all
	// convergence paths of one analysis. Paths grow with depth, so a long chain
	// would otherwise produce output quadratic in the number of bridges.
	maxSTPPathEntries = 200000
	// maxSTPBridgeMemberEntries bounds the chassis IDs reported across every
	// per-VLAN bridge state. Membership is shared rather than copied, but the
	// encoded response still repeats it once per VLAN and domain.
	maxSTPBridgeMemberEntries = 200000
	// maxSTPStateEntries bounds the bridge and port states reported across
	// every connected instance.
	maxSTPStateEntries = 1000000
	// maxSTPIsolatedInstances bounds the single-bridge instances of switches
	// with no link in a VLAN. They carry no loop, but many VLANs on many
	// unlinked switches would otherwise produce millions from a small document.
	maxSTPIsolatedInstances = 50000
)

// STPInstance is one connected spanning-tree domain for a VLAN.
type STPInstance struct {
	VLANID       int              `json:"vlanId"`
	Domain       int              `json:"domain"`
	RootBridgeID string           `json:"rootBridgeId"`
	RootName     string           `json:"rootName"`
	Bridges      []STPBridgeState `json:"bridges"`
	Ports        []STPPortState   `json:"ports"`
	Paths        []STPPath        `json:"paths"`
	// PathsTruncated reports that some bridge paths were omitted because the
	// analysis reached maxSTPPathEntries.
	PathsTruncated bool `json:"pathsTruncated,omitempty"`
	// BridgeMembersTruncated reports that some bridges omit their chassis IDs
	// because the analysis reached maxSTPBridgeMemberEntries.
	BridgeMembersTruncated bool `json:"bridgeMembersTruncated,omitempty"`
}

// STPBridgeState describes a logical bridge after stack/peer consolidation.
type STPBridgeState struct {
	BridgeID     string   `json:"bridgeId"`
	Name         string   `json:"name"`
	DeviceIDs    []string `json:"deviceIds"`
	Priority     int      `json:"priority"`
	RootPathCost int      `json:"rootPathCost"`
	RootPortIDs  []string `json:"rootPortIds"`
}

// STPPortState maps a logical STP decision back to a physical cable endpoint.
type STPPortState struct {
	PortID          string `json:"portId"`
	DeviceID        string `json:"deviceId"`
	LinkID          string `json:"linkId"`
	GroupID         string `json:"groupId,omitempty"`
	LogicalBridgeID string `json:"logicalBridgeId"`
	PeerBridgeID    string `json:"peerBridgeId"`
	Role            string `json:"role"`
	State           string `json:"state"`
}

// STPPath is the deterministic convergence path from one bridge to the root.
type STPPath struct {
	BridgeID  string   `json:"bridgeId"`
	BridgeIDs []string `json:"bridgeIds"`
	LinkIDs   []string `json:"linkIds"`
}

type stpBridge struct {
	ID        string
	Name      string
	DeviceIDs []string
	Priority  int
}

type stpEdge struct {
	ID      string
	GroupID string
	Left    string
	Right   string
	Links   []Link
}

type stpNeighbor struct {
	BridgeID string
	Edge     stpEdge
}

// stpBudget tracks the output entries one analysis may still materialize.
type stpBudget struct {
	paths    int
	members  int
	states   int
	isolated int
	// truncated reports that instances were omitted to stay within a budget.
	truncated bool
}

// bridgeMembers returns the shared, immutable membership slice when the
// member budget allows it; callers must not modify the returned slice.
func (budget *stpBudget) bridgeMembers(bridge stpBridge) ([]string, bool) {
	if len(bridge.DeviceIDs) > budget.members {
		return []string{}, false
	}
	budget.members -= len(bridge.DeviceIDs)
	return bridge.DeviceIDs, true
}

// SimulateSTP computes a deterministic common spanning tree per VLAN and
// connected switching domain.
func SimulateSTP(topology Topology, ports map[string]Port) []STPInstance {
	instances, _, _ := simulateSTP(context.Background(), topology, ports)
	return instances
}

// simulateSTP also reports whether instances were omitted to stay within a budget.
func simulateSTP(ctx context.Context, topology Topology, ports map[string]Port) ([]STPInstance, bool, error) {
	bridgeByDevice, bridges := stpLogicalBridges(topology)
	instances := []STPInstance{}
	budget := stpBudget{
		paths: maxSTPPathEntries, members: maxSTPBridgeMemberEntries,
		states: maxSTPStateEntries, isolated: maxSTPIsolatedInstances,
	}
	linkIndex := newSTPLinkIndex(topology, ports)
	cache := stpComponentCache{}
	for _, vlan := range topology.VLANs {
		if budget.states <= 0 {
			budget.truncated = true
			break
		}
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		edges := stpEdges(ports, bridgeByDevice, vlan.ID, linkIndex)
		components := stpComponents(edges)
		connectedBridges := make(map[string]struct{})
		for domain, component := range components {
			instance := cache.simulate(vlan.ID, domain+1, component, bridges, bridgeByDevice, &budget)
			budget.states -= len(instance.Bridges) + len(instance.Ports)
			instances = append(instances, instance)
			for _, edge := range component {
				connectedBridges[edge.Left] = struct{}{}
				connectedBridges[edge.Right] = struct{}{}
			}
		}
		isolated := stpActiveBridgeIDs(topology, bridgeByDevice, vlan.ID)
		slices.Sort(isolated)
		nextDomain := len(components) + 1
		for _, bridgeID := range isolated {
			if _, connected := connectedBridges[bridgeID]; connected {
				continue
			}
			if budget.isolated <= 0 {
				budget.truncated = true
				break
			}
			budget.isolated--
			bridge := bridges[bridgeID]
			members, complete := budget.bridgeMembers(bridge)
			instances = append(instances, STPInstance{
				VLANID: vlan.ID, Domain: nextDomain, RootBridgeID: bridgeID, RootName: bridge.Name,
				Bridges: []STPBridgeState{{
					BridgeID: bridgeID, Name: bridge.Name, DeviceIDs: members,
					Priority: bridge.Priority, RootPathCost: 0, RootPortIDs: []string{},
				}},
				Ports: []STPPortState{}, Paths: []STPPath{{BridgeID: bridgeID, BridgeIDs: []string{bridgeID}, LinkIDs: []string{}}},
				BridgeMembersTruncated: !complete,
			})
			nextDomain++
		}
	}
	slices.SortFunc(instances, func(left, right STPInstance) int {
		if result := cmp.Compare(left.VLANID, right.VLANID); result != 0 {
			return result
		}
		return cmp.Compare(left.Domain, right.Domain)
	})
	if budget.truncated && len(instances) > 0 {
		instances[len(instances)-1].PathsTruncated = true
	}
	return instances, budget.truncated, nil
}

func stpActiveBridgeIDs(topology Topology, bridgeByDevice map[string]string, vlanID int) []string {
	active := make(map[string]struct{})
	for _, device := range topology.Devices {
		bridgeID, isBridge := bridgeByDevice[device.ID]
		if !isBridge {
			continue
		}
		if slices.ContainsFunc(device.Ports, func(port Port) bool { return portCarriesVLAN(port, vlanID) }) {
			active[bridgeID] = struct{}{}
		}
	}
	bridgeIDs := make([]string, 0, len(active))
	for bridgeID := range active {
		bridgeIDs = append(bridgeIDs, bridgeID)
	}
	return bridgeIDs
}

func stpLogicalBridges(topology Topology) (map[string]string, map[string]stpBridge) {
	devices := make(map[string]Device, len(topology.Devices))
	for _, device := range topology.Devices {
		devices[device.ID] = device
	}
	bridgeByDevice := make(map[string]string)
	bridges := make(map[string]stpBridge)
	for _, system := range topology.SwitchSystems {
		bridge := stpBridge{ID: system.ID, Name: system.Name, Priority: 61440}
		for _, deviceID := range system.DeviceIDs {
			device, exists := devices[deviceID]
			if !exists || device.Category != DeviceCategorySwitch {
				continue
			}
			bridge.DeviceIDs = append(bridge.DeviceIDs, deviceID)
			bridge.Priority = min(bridge.Priority, normalizedSTPPriority(device.STPPriority))
			bridgeByDevice[deviceID] = bridge.ID
		}
		if len(bridge.DeviceIDs) > 0 {
			slices.Sort(bridge.DeviceIDs)
			bridges[bridge.ID] = bridge
		}
	}
	for _, device := range topology.Devices {
		if device.Category != DeviceCategorySwitch {
			continue
		}
		if _, grouped := bridgeByDevice[device.ID]; grouped {
			continue
		}
		bridgeByDevice[device.ID] = device.ID
		name := device.Hostname
		if name == "" {
			name = device.Name
		}
		bridges[device.ID] = stpBridge{
			ID: device.ID, Name: name, DeviceIDs: []string{device.ID}, Priority: normalizedSTPPriority(device.STPPriority),
		}
	}
	return bridgeByDevice, bridges
}

func normalizedSTPPriority(priority int) int {
	if priority == 0 {
		return defaultSTPPriority
	}
	return priority
}

// stpLinkIndex is built once per analysis; stpEdges runs once per VLAN.
// It works on forwarding links, so cables patched through panels form one
// edge between the active ports at both ends.
type stpLinkIndex struct {
	ordered     []Link
	links       map[string]Link
	groupByLink map[string]LinkGroup
}

func newSTPLinkIndex(topology Topology, ports map[string]Port) stpLinkIndex {
	forwarded, members := forwardingLinks(topology, ports)
	index := stpLinkIndex{
		ordered:     forwarded,
		links:       make(map[string]Link, len(topology.Links)),
		groupByLink: make(map[string]LinkGroup),
	}
	for _, link := range forwarded {
		index.links[link.ID] = link
		for _, memberID := range members[link.ID] {
			index.links[memberID] = link
		}
	}
	for _, group := range topology.LinkGroups {
		for _, linkID := range group.LinkIDs {
			index.groupByLink[linkID] = group
			if link, exists := index.links[linkID]; exists {
				index.groupByLink[link.ID] = group
			}
		}
	}
	return index
}

func stpEdges(ports map[string]Port, bridgeByDevice map[string]string, vlanID int, index stpLinkIndex) []stpEdge {
	links, groupByLink := index.links, index.groupByLink
	eligible := func(link Link) (string, string, bool) {
		left, leftExists := bridgeByDevice[link.SourceDeviceID]
		right, rightExists := bridgeByDevice[link.TargetDeviceID]
		if !leftExists || !rightExists || left == right || !slices.Contains(link.VLANIDs, vlanID) ||
			!portCarriesVLAN(ports[link.SourcePortID], vlanID) || !portCarriesVLAN(ports[link.TargetPortID], vlanID) {
			return "", "", false
		}
		if left > right {
			left, right = right, left
		}
		return left, right, true
	}
	edges := []stpEdge{}
	processedGroups := make(map[string]struct{})
	for _, link := range index.ordered {
		group, grouped := groupByLink[link.ID]
		if !grouped {
			left, right, ok := eligible(link)
			if ok {
				edges = append(edges, stpEdge{ID: link.ID, Left: left, Right: right, Links: []Link{link}})
			}
			continue
		}
		if _, processed := processedGroups[group.ID]; processed {
			continue
		}
		processedGroups[group.ID] = struct{}{}
		memberIDs := group.LinkIDs
		if group.Mode == LinkGroupModeFailover {
			memberIDs = []string{group.PrimaryLinkID}
		}
		byPair := make(map[string][]Link)
		// Several cables of one patched run resolve to the same forwarding link.
		counted := make(map[string]struct{}, len(memberIDs))
		for _, linkID := range memberIDs {
			member, exists := links[linkID]
			if !exists {
				continue
			}
			if _, duplicate := counted[member.ID]; duplicate {
				continue
			}
			counted[member.ID] = struct{}{}
			left, right, ok := eligible(member)
			if !ok {
				continue
			}
			key := left + "\x00" + right
			byPair[key] = append(byPair[key], member)
		}
		keys := make([]string, 0, len(byPair))
		for key := range byPair {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		for pairIndex, key := range keys {
			members := byPair[key]
			left, right, _ := eligible(members[0])
			edgeID := group.ID
			if len(keys) > 1 {
				edgeID = fmt.Sprintf("%s:%d", group.ID, pairIndex+1)
			}
			edges = append(edges, stpEdge{ID: edgeID, GroupID: group.ID, Left: left, Right: right, Links: members})
		}
	}
	slices.SortFunc(edges, func(left, right stpEdge) int { return cmp.Compare(left.ID, right.ID) })
	return edges
}

func stpComponents(edges []stpEdge) [][]stpEdge {
	adjacency := make(map[string][]stpEdge)
	for _, edge := range edges {
		adjacency[edge.Left] = append(adjacency[edge.Left], edge)
		adjacency[edge.Right] = append(adjacency[edge.Right], edge)
	}
	bridgeIDs := make([]string, 0, len(adjacency))
	for bridgeID := range adjacency {
		bridgeIDs = append(bridgeIDs, bridgeID)
	}
	slices.Sort(bridgeIDs)
	visited := make(map[string]struct{})
	components := [][]stpEdge{}
	for _, start := range bridgeIDs {
		if _, exists := visited[start]; exists {
			continue
		}
		queue := []string{start}
		edgesByID := make(map[string]stpEdge)
		visited[start] = struct{}{}
		for len(queue) > 0 {
			current := queue[0]
			queue = queue[1:]
			for _, edge := range adjacency[current] {
				edgesByID[edge.ID] = edge
				next := edge.Left
				if next == current {
					next = edge.Right
				}
				if _, exists := visited[next]; !exists {
					visited[next] = struct{}{}
					queue = append(queue, next)
				}
			}
		}
		component := make([]stpEdge, 0, len(edgesByID))
		for _, edge := range edgesByID {
			component = append(component, edge)
		}
		slices.SortFunc(component, func(left, right stpEdge) int { return cmp.Compare(left.ID, right.ID) })
		if len(component) > 0 {
			components = append(components, component)
		}
	}
	return components
}

func simulateSTPComponent(vlanID, domain int, edges []stpEdge, bridges map[string]stpBridge, bridgeByDevice map[string]string, budget *stpBudget) STPInstance {
	componentBridgeIDs := make(map[string]struct{})
	adjacency := make(map[string][]stpNeighbor)
	for _, edge := range edges {
		componentBridgeIDs[edge.Left] = struct{}{}
		componentBridgeIDs[edge.Right] = struct{}{}
		adjacency[edge.Left] = append(adjacency[edge.Left], stpNeighbor{BridgeID: edge.Right, Edge: edge})
		adjacency[edge.Right] = append(adjacency[edge.Right], stpNeighbor{BridgeID: edge.Left, Edge: edge})
	}
	bridgeIDs := make([]string, 0, len(componentBridgeIDs))
	for bridgeID := range componentBridgeIDs {
		bridgeIDs = append(bridgeIDs, bridgeID)
	}
	slices.SortFunc(bridgeIDs, func(left, right string) int { return compareSTPBridge(bridges[left], bridges[right]) })
	rootID := bridgeIDs[0]
	for bridgeID := range adjacency {
		slices.SortFunc(adjacency[bridgeID], func(left, right stpNeighbor) int {
			if result := cmp.Compare(left.Edge.ID, right.Edge.ID); result != 0 {
				return result
			}
			return cmp.Compare(left.BridgeID, right.BridgeID)
		})
	}
	distance := map[string]int{rootID: 0}
	parentBridge := make(map[string]string)
	parentEdge := make(map[string]string)
	edgesByID := make(map[string]stpEdge, len(edges))
	for _, edge := range edges {
		edgesByID[edge.ID] = edge
	}
	queue := []string{rootID}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		for _, neighbor := range adjacency[current] {
			if _, seen := distance[neighbor.BridgeID]; seen {
				continue
			}
			distance[neighbor.BridgeID] = distance[current] + 1
			parentBridge[neighbor.BridgeID] = current
			parentEdge[neighbor.BridgeID] = neighbor.Edge.ID
			queue = append(queue, neighbor.BridgeID)
		}
	}
	instance := STPInstance{VLANID: vlanID, Domain: domain, RootBridgeID: rootID, RootName: bridges[rootID].Name}
	for _, bridgeID := range bridgeIDs {
		bridge := bridges[bridgeID]
		rootPorts := []string{}
		if edgeID := parentEdge[bridgeID]; edgeID != "" {
			for _, link := range edgesByID[edgeID].Links {
				if bridgeByDevice[link.SourceDeviceID] == bridgeID {
					rootPorts = append(rootPorts, link.SourcePortID)
				} else if bridgeByDevice[link.TargetDeviceID] == bridgeID {
					rootPorts = append(rootPorts, link.TargetPortID)
				}
			}
		}
		slices.Sort(rootPorts)
		members, membersComplete := budget.bridgeMembers(bridge)
		if !membersComplete {
			instance.BridgeMembersTruncated = true
		}
		instance.Bridges = append(instance.Bridges, STPBridgeState{
			BridgeID: bridgeID, Name: bridge.Name, DeviceIDs: members, Priority: bridge.Priority,
			RootPathCost: distance[bridgeID], RootPortIDs: rootPorts,
		})
		if path, complete := buildSTPPath(bridgeID, rootID, parentBridge, parentEdge, edgesByID, &budget.paths); complete {
			instance.Paths = append(instance.Paths, path)
		} else {
			instance.PathsTruncated = true
		}
	}
	for _, edge := range edges {
		leftRole, rightRole := stpEdgeRoles(edge, parentBridge, parentEdge, distance, bridges)
		for _, link := range edge.Links {
			instance.Ports = append(instance.Ports,
				stpPhysicalPortState(link.SourcePortID, link.SourceDeviceID, link.ID, edge.GroupID, bridgeByDevice, edge, leftRole, rightRole),
				stpPhysicalPortState(link.TargetPortID, link.TargetDeviceID, link.ID, edge.GroupID, bridgeByDevice, edge, leftRole, rightRole),
			)
		}
	}
	slices.SortFunc(instance.Ports, func(left, right STPPortState) int {
		if result := cmp.Compare(left.LinkID, right.LinkID); result != 0 {
			return result
		}
		return cmp.Compare(left.PortID, right.PortID)
	})
	return instance
}

// stpComponentCache reuses a component simulation for every VLAN that spans
// the same edges; trunks usually carry identical VLAN lists, so most VLANs
// would otherwise repeat the same work. A reused instance shares its slices,
// which are never modified after simulation, and is still charged to the
// output budget so the total response stays bounded.
type stpComponentCache map[string]STPInstance

func (cache stpComponentCache) simulate(vlanID, domain int, edges []stpEdge, bridges map[string]stpBridge, bridgeByDevice map[string]string, budget *stpBudget) STPInstance {
	var key strings.Builder
	for _, edge := range edges {
		key.WriteString(edge.ID)
		for _, link := range edge.Links {
			key.WriteByte(0)
			key.WriteString(link.ID)
		}
		key.WriteByte(1)
	}
	if cached, exists := cache[key.String()]; exists && !cached.PathsTruncated && !cached.BridgeMembersTruncated {
		paths, members := stpInstanceCost(cached)
		if paths <= budget.paths && members <= budget.members {
			budget.paths -= paths
			budget.members -= members
			cached.VLANID, cached.Domain = vlanID, domain
			return cached
		}
	}
	instance := simulateSTPComponent(vlanID, domain, edges, bridges, bridgeByDevice, budget)
	cache[key.String()] = instance
	return instance
}

// stpInstanceCost mirrors what buildSTPPath and bridgeMembers charge.
func stpInstanceCost(instance STPInstance) (paths, members int) {
	for _, path := range instance.Paths {
		paths += len(path.BridgeIDs) + len(path.LinkIDs)
	}
	for _, bridge := range instance.Bridges {
		members += len(bridge.DeviceIDs)
	}
	return paths, members
}

func compareSTPBridge(left, right stpBridge) int {
	if result := cmp.Compare(left.Priority, right.Priority); result != 0 {
		return result
	}
	return cmp.Compare(left.ID, right.ID)
}

func stpEdgeRoles(edge stpEdge, parentBridge map[string]string, parentEdge map[string]string, distance map[string]int, bridges map[string]stpBridge) (string, string) {
	if parentEdge[edge.Left] == edge.ID && parentBridge[edge.Left] == edge.Right {
		return STPRoleRoot, STPRoleDesignated
	}
	if parentEdge[edge.Right] == edge.ID && parentBridge[edge.Right] == edge.Left {
		return STPRoleDesignated, STPRoleRoot
	}
	leftWins := distance[edge.Left] < distance[edge.Right]
	if distance[edge.Left] == distance[edge.Right] {
		leftWins = compareSTPBridge(bridges[edge.Left], bridges[edge.Right]) < 0
	}
	if leftWins {
		return STPRoleDesignated, STPRoleBlocked
	}
	return STPRoleBlocked, STPRoleDesignated
}

func stpPhysicalPortState(portID, deviceID, linkID, groupID string, bridgeByDevice map[string]string, edge stpEdge, leftRole, rightRole string) STPPortState {
	bridgeID := bridgeByDevice[deviceID]
	role := leftRole
	peer := edge.Right
	if bridgeID == edge.Right {
		role = rightRole
		peer = edge.Left
	}
	state := STPStateForwarding
	if role == STPRoleBlocked {
		state = STPStateBlocking
	}
	return STPPortState{
		PortID: portID, DeviceID: deviceID, LinkID: linkID, GroupID: groupID,
		LogicalBridgeID: bridgeID, PeerBridgeID: peer, Role: role, State: state,
	}
}

// buildSTPPath materializes one bridge's path to the root while charging every
// emitted ID to the shared budget. It reports false, and stops walking, once the
// budget is exhausted so the total work stays bounded.
func buildSTPPath(bridgeID, rootID string, parentBridge, parentEdge map[string]string, edges map[string]stpEdge, budget *int) (STPPath, bool) {
	if *budget <= 0 {
		return STPPath{}, false
	}
	*budget--
	path := STPPath{BridgeID: bridgeID, BridgeIDs: []string{bridgeID}, LinkIDs: []string{}}
	current := bridgeID
	for current != rootID {
		edgeID, exists := parentEdge[current]
		if !exists {
			break
		}
		for _, link := range edges[edgeID].Links {
			if *budget <= 0 {
				return STPPath{}, false
			}
			*budget--
			path.LinkIDs = append(path.LinkIDs, link.ID)
		}
		if *budget <= 0 {
			return STPPath{}, false
		}
		*budget--
		current = parentBridge[current]
		path.BridgeIDs = append(path.BridgeIDs, current)
	}
	return path, true
}
