package model

import "slices"

// forwardingLinks returns the topology's links as the data plane sees them.
// Patch panels are passive: a front cable, the rear mapping behind the same
// panel port and the next front cable form one electrical path. Every chain
// that crosses panels and ends on active ports at both sides becomes one
// synthetic link from the first active port to the last; it keeps the ID of
// its first cable, and members maps that ID to every cable ID in the chain, in
// order. A chain that dead-ends on a panel carries no traffic and is dropped.
//
// Cables that touch a panel inherit only the native VLAN when they are drawn
// (panel ports are unconfigured), so a synthetic link carries every VLAN its
// two active end ports both forward.
func forwardingLinks(topology Topology, ports map[string]Port) (links []Link, members map[string][]string) {
	panels := make(map[string]struct{})
	for _, device := range topology.Devices {
		if device.Category == DeviceCategoryPatchPanel {
			panels[device.ID] = struct{}{}
		}
	}
	links = make([]Link, 0, len(topology.Links))
	members = make(map[string][]string)
	if len(panels) == 0 {
		return append(links, topology.Links...), members
	}
	byTermination := make(map[string]Link, 2*len(topology.Links))
	for _, link := range topology.Links {
		byTermination[link.SourcePortID+"\x00"+string(link.EffectiveSourceSide())] = link
		byTermination[link.TargetPortID+"\x00"+string(link.EffectiveTargetSide())] = link
	}
	onPanel := func(deviceID string) bool {
		_, ok := panels[deviceID]
		return ok
	}
	emitted := make(map[string]struct{})
	for _, link := range topology.Links {
		if !onPanel(link.SourceDeviceID) && !onPanel(link.TargetDeviceID) {
			links = append(links, link)
			continue
		}
		// Walk from each active end of this cable through the panels.
		for _, start := range []struct {
			portID, deviceID string
		}{{link.SourcePortID, link.SourceDeviceID}, {link.TargetPortID, link.TargetDeviceID}} {
			if onPanel(start.deviceID) {
				continue
			}
			chain, endPortID, ok := walkPanels(link, start.portID, byTermination, onPanel)
			if !ok {
				continue
			}
			first, last := chain[0], chain[len(chain)-1]
			key := min(first, last) + "\x00" + max(first, last)
			if _, done := emitted[key]; done {
				continue
			}
			emitted[key] = struct{}{}
			source, target := ports[start.portID], ports[endPortID]
			links = append(links, Link{
				ID:             first,
				SourceDeviceID: source.DeviceID, SourcePortID: source.ID,
				TargetDeviceID: target.DeviceID, TargetPortID: target.ID,
				CableType: link.CableType,
				VLANIDs:   sharedVLANs(source, target),
			})
			members[first] = chain
		}
	}
	return links, members
}

// walkPanels follows a cable from an active port through any number of panel
// ports (entering one plane, leaving through the other) until it reaches an
// active port. It reports false when the chain dead-ends or loops on panels.
func walkPanels(first Link, fromPortID string, byTermination map[string]Link, onPanel func(string) bool) ([]string, string, bool) {
	chain := []string{}
	visited := make(map[string]struct{})
	link, from := first, fromPortID
	for {
		if _, seen := visited[link.ID]; seen {
			return nil, "", false
		}
		visited[link.ID] = struct{}{}
		chain = append(chain, link.ID)
		portID, deviceID, side := link.TargetPortID, link.TargetDeviceID, link.EffectiveTargetSide()
		if link.TargetPortID == from && link.SourcePortID != from {
			portID, deviceID, side = link.SourcePortID, link.SourceDeviceID, link.EffectiveSourceSide()
		}
		if !onPanel(deviceID) {
			return chain, portID, true
		}
		opposite := LinkEndpointSideRear
		if side == LinkEndpointSideRear {
			opposite = LinkEndpointSideFront
		}
		next, exists := byTermination[portID+"\x00"+string(opposite)]
		if !exists {
			return nil, "", false
		}
		link, from = next, portID
	}
}

func sharedVLANs(left, right Port) []int {
	shared := []int{}
	for _, vlanID := range append([]int{left.NativeVLAN}, left.AllowedVLANs...) {
		if vlanID > 0 && portCarriesVLAN(left, vlanID) && portCarriesVLAN(right, vlanID) && !slices.Contains(shared, vlanID) {
			shared = append(shared, vlanID)
		}
	}
	slices.Sort(shared)
	return shared
}
