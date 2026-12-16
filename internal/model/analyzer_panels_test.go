package model

import (
	"slices"
	"testing"
)

func testPatchPanel(t *testing.T, name string, portCount int) Device {
	t.Helper()
	panel := stpTestSwitch(t, name, portCount)
	panel.Category = DeviceCategoryPatchPanel
	for index := range panel.Ports {
		panel.Ports[index].Mode = PortModeUnconfigured
		panel.Ports[index].NativeVLAN = 0
		panel.Ports[index].AllowedVLANs = nil
	}
	return panel
}

// patchedLinks cables source to target through two panels the way the UI
// draws it: front patch cables carry only the native VLAN and the rear
// permanent link carries none.
func patchedLinks(t *testing.T, source Port, left, right Device, port int, target Port) []Link {
	t.Helper()
	front := newTestLink(t, source, left.Ports[port])
	rear := newTestLink(t, left.Ports[port], right.Ports[port])
	rear.SourceSide, rear.TargetSide, rear.VLANIDs = LinkEndpointSideRear, LinkEndpointSideRear, []int{}
	back := newTestLink(t, right.Ports[port], target)
	return []Link{front, rear, back}
}

func TestAnalyzeTreatsPatchPanelsAsPassive(t *testing.T) {
	t.Parallel()
	left, right := stpTestSwitch(t, "LEFT", 2), stpTestSwitch(t, "RIGHT", 2)
	panelA, panelB := testPatchPanel(t, "PANEL A", 2), testPatchPanel(t, "PANEL B", 2)
	links := patchedLinks(t, left.Ports[0], panelA, panelB, 0, right.Ports[0])
	topology := stpTestTopology([]Device{left, panelA, panelB, right}, links)
	topology.VLANs = append(topology.VLANs, VLAN{ID: 10, Name: "Users", ColorHex: "#336699"})

	analysis := Analyze(topology)
	for _, issue := range analysis.Issues {
		if issue.Kind == "tagged_vlan_drop" || issue.Kind == "native_vlan_mismatch" {
			t.Fatalf("issue %#v: a patch panel must not drop or retag VLANs", issue)
		}
	}
	path, err := TracePath(topology, left.Ports[0].ID, right.Ports[0].ID, 10)
	want := []string{links[0].ID, links[1].ID, links[2].ID}
	if err != nil || !slices.Equal(path, want) {
		t.Fatalf("TracePath() = %v, %v; want every patched cable %v", path, err, want)
	}
	reverse, err := TracePath(topology, right.Ports[0].ID, left.Ports[0].ID, 10)
	slices.Reverse(want)
	if err != nil || !slices.Equal(reverse, want) {
		t.Fatalf("reverse TracePath() = %v, %v; want cables in travel order %v", reverse, err, want)
	}
}

func TestAnalyzeFindsLoopClosedThroughPatchPanels(t *testing.T) {
	t.Parallel()
	left, right := stpTestSwitch(t, "LEFT", 2), stpTestSwitch(t, "RIGHT", 2)
	panelA, panelB := testPatchPanel(t, "PANEL A", 2), testPatchPanel(t, "PANEL B", 2)
	links := append([]Link{newTestLink(t, left.Ports[1], right.Ports[1])},
		patchedLinks(t, left.Ports[0], panelA, panelB, 0, right.Ports[0])...)
	analysis := Analyze(stpTestTopology([]Device{left, panelA, panelB, right}, links))
	if len(analysis.Loops) != 1 || len(analysis.Loops[0].DeviceIDs) != 2 {
		t.Fatalf("Loops = %#v, want one loop between the two switches", analysis.Loops)
	}
}

func TestAnalyzeReportsCableBackIntoSameSwitch(t *testing.T) {
	t.Parallel()
	device := stpTestSwitch(t, "LOOPED", 2)
	link := newTestLink(t, device.Ports[0], device.Ports[1])
	analysis := Analyze(stpTestTopology([]Device{device}, []Link{link}))
	if len(analysis.Loops) != 1 || !slices.Equal(analysis.Loops[0].LinkIDs, []string{link.ID}) ||
		!slices.Equal(analysis.Loops[0].DeviceIDs, []string{device.ID}) {
		t.Fatalf("Loops = %#v, want the self-cable reported on its switch", analysis.Loops)
	}
}

func TestAnalyzeLoopListsOnlyDevicesOnTheCycle(t *testing.T) {
	t.Parallel()
	root := stpTestSwitch(t, "ROOT", 3)
	root.STPPriority = 4096
	a, b := stpTestSwitch(t, "A", 3), stpTestSwitch(t, "B", 3)
	c, d := stpTestSwitch(t, "C", 3), stpTestSwitch(t, "D", 3)
	links := []Link{
		newTestLink(t, root.Ports[0], a.Ports[0]),
		newTestLink(t, a.Ports[1], b.Ports[0]),
		newTestLink(t, b.Ports[1], root.Ports[1]),
		newTestLink(t, b.Ports[2], c.Ports[0]),
		newTestLink(t, c.Ports[1], d.Ports[0]),
	}
	analysis := Analyze(stpTestTopology([]Device{root, a, b, c, d}, links))
	want := []string{root.ID, a.ID, b.ID}
	slices.Sort(want)
	if len(analysis.Loops) != 1 || !slices.Equal(analysis.Loops[0].DeviceIDs, want) {
		t.Fatalf("Loops = %#v, want only the triangle %v, not the tail", analysis.Loops, want)
	}
}

func TestTracePathHonorsCableVLANList(t *testing.T) {
	t.Parallel()
	left, right := stpTestSwitch(t, "LEFT", 1), stpTestSwitch(t, "RIGHT", 1)
	link := newTestLink(t, left.Ports[0], right.Ports[0]) // lists VLAN 1 only
	topology := stpTestTopology([]Device{left, right}, []Link{link})
	if _, err := TracePath(topology, left.Ports[0].ID, right.Ports[0].ID, 10); err == nil {
		t.Fatal("TracePath() crossed a cable that does not list VLAN 10")
	}
	if path, err := TracePath(topology, left.Ports[0].ID, right.Ports[0].ID, 1); err != nil || len(path) != 1 {
		t.Fatalf("TracePath(VLAN 1) = %v, %v", path, err)
	}
}

func TestSTPCacheKeepsPerVLANResultsIndependent(t *testing.T) {
	t.Parallel()
	left, right := stpTestSwitch(t, "LEFT", 2), stpTestSwitch(t, "RIGHT", 2)
	first := newTestLink(t, left.Ports[0], right.Ports[0])
	second := newTestLink(t, left.Ports[1], right.Ports[1])
	first.VLANIDs, second.VLANIDs = []int{1, 10}, []int{1, 10}
	topology := stpTestTopology([]Device{left, right}, []Link{first, second})
	topology.VLANs = append(topology.VLANs, VLAN{ID: 10, Name: "Users", ColorHex: "#336699"})
	analysis := Analyze(topology)
	if len(analysis.STP) != 2 || analysis.STP[0].VLANID != 1 || analysis.STP[1].VLANID != 10 {
		t.Fatalf("STP = %#v, want one instance per VLAN with its own VLAN ID", analysis.STP)
	}
	if len(analysis.Loops) != 2 {
		t.Fatalf("Loops = %#v, want the parallel cables reported in both VLANs", analysis.Loops)
	}
}

func TestLACPGroupListingBothPatchCordsOfEachRunIsOneLinkPerRun(t *testing.T) {
	t.Parallel()
	left, right := stpTestSwitch(t, "LEFT", 2), stpTestSwitch(t, "RIGHT", 2)
	panelA, panelB := testPatchPanel(t, "PANEL A", 2), testPatchPanel(t, "PANEL B", 2)
	first := patchedLinks(t, left.Ports[0], panelA, panelB, 0, right.Ports[0])
	second := patchedLinks(t, left.Ports[1], panelA, panelB, 1, right.Ports[1])
	topology := stpTestTopology([]Device{left, panelA, panelB, right}, append(first, second...))
	// The group names the patch cord at both ends of each run.
	topology.LinkGroups = []LinkGroup{{
		ID: "00000000-0000-4000-8000-0000000000a1", Name: "LAG", Mode: LinkGroupModeLACP,
		LinkIDs: []string{first[0].ID, first[2].ID, second[0].ID, second[2].ID},
	}}

	analysis := Analyze(topology)
	for _, issue := range analysis.Issues {
		if issue.Kind == "lacp_device_pair_mismatch" {
			t.Errorf("issue %#v: both runs connect the same two switches", issue)
		}
	}
	seen := map[string]struct{}{}
	for _, instance := range analysis.STP {
		for _, port := range instance.Ports {
			key := port.PortID + "\x00" + port.LinkID
			if _, duplicate := seen[key]; duplicate {
				t.Errorf("port state for port %s on link %s is reported twice", port.PortID, port.LinkID)
			}
			seen[key] = struct{}{}
		}
	}
}

func TestLACPGroupReportsMixedMediaOnAnyPatchCord(t *testing.T) {
	t.Parallel()
	left, right := stpTestSwitch(t, "LEFT", 2), stpTestSwitch(t, "RIGHT", 2)
	panelA, panelB := testPatchPanel(t, "PANEL A", 2), testPatchPanel(t, "PANEL B", 2)
	first := patchedLinks(t, left.Ports[0], panelA, panelB, 0, right.Ports[0])
	second := patchedLinks(t, left.Ports[1], panelA, panelB, 1, right.Ports[1])
	// Only the far-end cord of the second run differs.
	second[2].CableType = "OM4"
	if second[2].CableType == first[0].CableType {
		t.Fatal("test needs two different cable types")
	}
	topology := stpTestTopology([]Device{left, panelA, panelB, right}, append(first, second...))
	topology.LinkGroups = []LinkGroup{{
		ID: "00000000-0000-4000-8000-0000000000a2", Name: "LAG", Mode: LinkGroupModeLACP,
		LinkIDs: []string{first[0].ID, first[2].ID, second[0].ID, second[2].ID},
	}}
	if !slices.ContainsFunc(Analyze(topology).Issues, func(issue Issue) bool { return issue.Kind == "aggregation_media_mismatch" }) {
		t.Error("a member cord with different media is not reported")
	}
}
