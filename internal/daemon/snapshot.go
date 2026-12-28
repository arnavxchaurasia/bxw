package daemon

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/chromedp/cdproto/accessibility"
	"github.com/chromedp/cdproto/cdp"
)

// SnapNode represents one node in an accessibility snapshot, labeled with an e-ref.
type SnapNode struct {
	Ref      string   `json:"ref"`
	Depth    int      `json:"depth"`
	Role     string   `json:"role"`
	Name     string   `json:"name,omitempty"`
	Value    string   `json:"value,omitempty"`
	Href     string   `json:"href,omitempty"`
	Props    []string `json:"props,omitempty"`
	Identity string   `json:"identity,omitempty"`
}

// RefDescriptor is the stable identity of a ref (role + accessible name + structural identity).
// It re-resolves a ref after a benign re-render or DOM insertion above the node,
// so an agent's eN keeps pointing at the same logical element across snapshots.
type RefDescriptor struct {
	Role     string `json:"role"`
	Name     string `json:"name"`
	Identity string `json:"identity,omitempty"`
}

// findRefByDescriptor returns the ref of the node matching want's Identity (preferred,
// works even for empty-named inputs) or role+name.
func findRefByDescriptor(nodes []SnapNode, want RefDescriptor) (string, bool) {
	if want.Identity != "" {
		for _, n := range nodes {
			if n.Identity == want.Identity {
				return n.Ref, true
			}
		}
	}
	if want.Name == "" {
		return "", false
	}
	for _, n := range nodes {
		if n.Role == want.Role && n.Name == want.Name {
			return n.Ref, true
		}
	}
	return "", false
}

// refNum parses the integer N from an "eN" ref, or returns 0.
func refNum(ref string) int {
	if len(ref) < 2 || ref[0] != 'e' {
		return 0
	}
	n, err := strconv.Atoi(ref[1:])
	if err != nil {
		return 0
	}
	return n
}

// reconcileRefsByIdentity preserves existing e-ref numbers across a post-action
// recapture of the same page. A node whose stable Identity still exists keeps
// its old eN (only its backend node id is refreshed); nodes that vanished are
// dropped; genuinely new nodes get fresh numbers past the highest existing one
// so they never collide with a reused ref.
//
// This stops one interaction on a dynamic page (toggling a checkbox, opening an
// apply modal) from orphaning every other ref — previously the whole map was
// rebuilt with e1.. renumbered by traversal order, so a sibling ref the agent
// still held ("e32") was dropped and rejected as "not in this tab's latest
// snapshot", forcing a full re-snapshot between every single interaction.
func reconcileRefsByIdentity(
	oldDescs map[string]RefDescriptor,
	newRefs map[string]cdp.BackendNodeID,
	newDescs map[string]RefDescriptor,
) (map[string]cdp.BackendNodeID, map[string]RefDescriptor) {
	oldByIdentity := make(map[string]string, len(oldDescs))
	maxNum := 0
	for ref, d := range oldDescs {
		if n := refNum(ref); n > maxNum {
			maxNum = n
		}
		if d.Identity != "" {
			oldByIdentity[d.Identity] = ref
		}
	}

	outRefs := make(map[string]cdp.BackendNodeID, len(newRefs))
	outDescs := make(map[string]RefDescriptor, len(newDescs))
	usedOld := make(map[string]bool)
	var fresh []string // new refs with no identity match, numbered after reuse

	for ref, d := range newDescs {
		if d.Identity != "" {
			if old, ok := oldByIdentity[d.Identity]; ok && !usedOld[old] {
				usedOld[old] = true
				outRefs[old] = newRefs[ref]
				outDescs[old] = d
				continue
			}
		}
		fresh = append(fresh, ref)
	}

	sort.Strings(fresh) // deterministic numbering for genuinely new nodes
	for _, ref := range fresh {
		maxNum++
		nref := fmt.Sprintf("e%d", maxNum)
		outRefs[nref] = newRefs[ref]
		outDescs[nref] = newDescs[ref]
	}
	return outRefs, outDescs
}

// Snapshot is the formatted accessibility snapshot of a tab.
type Snapshot struct {
	URL               string                    `json:"url"`
	Title             string                    `json:"title"`
	Nodes             []SnapNode                `json:"nodes"`
	Hash              string                    `json:"hash,omitempty"`
	Diff              string                    `json:"diff,omitempty"`
	Unchanged         bool                      `json:"unchanged,omitempty"`
	PageReplaced      bool                      `json:"page_replaced,omitempty"`
	Elided            map[string]int            `json:"elided,omitempty"`
	Memoized          map[string]MemoizedRegion `json:"memoized,omitempty"`
	TotalNodes        int                       `json:"total_nodes,omitempty"`
	Truncated         bool                      `json:"truncated,omitempty"`
	InjectionWarnings []string                  `json:"injection_warnings,omitempty"`
}

var skipRoles = map[string]bool{
	"generic": true, "none": true, "presentation": true, "InlineTextBox": true,
	"LineBreak": true, "RootWebArea": true, "paragraph": true, "group": true,
	"Section": true, "LayoutTable": true, "LayoutTableRow": true, "LayoutTableCell": true,
	"LabelText": true, "MenuListPopup": true, "ListMarker": true, "separator": true,
}

var boolProps = map[string]bool{
	"focused": true, "disabled": true, "checked": true, "expanded": true,
	"selected": true, "required": true, "readonly": true, "pressed": true,
	"modal": true, "multiselectable": true, "password": true,
}

var leafRoles = map[string]bool{
	"textbox": true, "searchbox": true, "spinbutton": true, "password": true,
}

// buildSnapshot traverses an accessibility tree and assigns sequential e1, e2... refs.
// It returns the nodes, a ref→backend-node map (fast-path resolution), and a
// ref→descriptor map (F1 stable identity for re-resolution after a re-render).
func buildSnapshot(nodes []*accessibility.Node) ([]SnapNode, map[string]cdp.BackendNodeID, map[string]RefDescriptor) {
	return buildSnapshotOffset(nodes, 0)
}

func buildSnapshotOffset(nodes []*accessibility.Node, refOffset int) ([]SnapNode, map[string]cdp.BackendNodeID, map[string]RefDescriptor) {
	byID := make(map[accessibility.NodeID]*accessibility.Node, len(nodes))
	var root *accessibility.Node
	for _, n := range nodes {
		byID[n.NodeID] = n
		if n.ParentID == "" && root == nil {
			root = n
		}
	}
	b := &snapBuilder{
		byID:          byID,
		refs:          make(map[string]cdp.BackendNodeID),
		descs:         make(map[string]RefDescriptor),
		siblingCounts: make(map[string]int),
		refOffset:     refOffset,
	}
	if root != nil {
		b.walk(root, 0, "", "")
	}
	return b.out, b.refs, b.descs
}

type snapBuilder struct {
	byID          map[accessibility.NodeID]*accessibility.Node
	out           []SnapNode
	refs          map[string]cdp.BackendNodeID
	descs         map[string]RefDescriptor
	siblingCounts map[string]int
	refOffset     int
}

func (b *snapBuilder) walk(n *accessibility.Node, depth int, parentName, labeledAncestor string) {
	role := axString(n.Role)
	name := axString(n.Name)

	if role == "generic" && editable(n) {
		role = "textbox"
	}
	for _, p := range n.Properties {
		if p.Name == "password" && axString(p.Value) == "true" {
			role = "password"
			break
		}
	}

	keep := !n.Ignored && !skipRoles[role] && role != ""
	if strings.HasPrefix(name, "● bxw:") || strings.HasPrefix(name, "● [bxw]") {
		return
	}
	if role == "StaticText" && (!hasWord(name) || name == parentName) {
		keep = false
	}

	childDepth := depth
	childParent := parentName
	childAncestor := labeledAncestor

	if keep && leafRoles[role] {
		b.add(n, depth, role, name, labeledAncestor)
		return
	}

	if keep {
		b.add(n, depth, role, name, labeledAncestor)
		childDepth = depth + 1
		childParent = name
		if name != "" {
			childAncestor = clipText(name, 40)
		}
	}

	for _, id := range n.ChildIDs {
		if c := b.byID[id]; c != nil {
			b.walk(c, childDepth, childParent, childAncestor)
		}
	}
}

func (b *snapBuilder) add(n *accessibility.Node, depth int, role, name, labeledAncestor string) {
	ref := fmt.Sprintf("e%d", b.refOffset+len(b.out)+1)
	if n.BackendDOMNodeID != 0 {
		b.refs[ref] = n.BackendDOMNodeID
	}
	clippedName := clipText(name, 80)
	sibKey := labeledAncestor + "|" + role
	idx := b.siblingCounts[sibKey]
	b.siblingCounts[sibKey] = idx + 1
	identity := fmt.Sprintf("%s|%s|%s|%d", role, clippedName, labeledAncestor, idx)

	b.descs[ref] = RefDescriptor{Role: role, Name: clippedName, Identity: identity}
	b.out = append(b.out, SnapNode{
		Ref:      ref,
		Depth:    depth,
		Role:     role,
		Name:     clippedName,
		Value:    clipText(axString(n.Value), 80),
		Props:    axProps(n),
		Identity: identity,
	})
}

func hasWord(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

func editable(n *accessibility.Node) bool {
	for _, p := range n.Properties {
		if p.Name == "editable" && axString(p.Value) != "" {
			return true
		}
	}
	return false
}

func axString(v *accessibility.Value) string {
	if v == nil || len(v.Value) == 0 {
		return ""
	}
	var x any
	if err := json.Unmarshal([]byte(v.Value), &x); err != nil {
		return strings.Trim(string(v.Value), "\"")
	}
	switch t := x.(type) {
	case string:
		return strings.Join(strings.Fields(t), " ")
	case nil:
		return ""
	default:
		return fmt.Sprint(t)
	}
}

func axProps(n *accessibility.Node) []string {
	var out []string
	for _, p := range n.Properties {
		name := string(p.Name)
		val := axString(p.Value)
		switch {
		case boolProps[name] && (val == "true" || val == "mixed"):
			if val == "mixed" {
				name += "=mixed"
			}
			out = append(out, name)
		case name == "level" && val != "":
			out = append(out, "level="+val)
		}
	}
	return out
}

func clipText(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// Text formats the snapshot as readable indented lines with refs, or diff if present.
func (s Snapshot) Text() string {
	if s.Unchanged {
		return "unchanged\n"
	}
	if s.Diff != "" {
		return s.Diff
	}
	var b strings.Builder
	if len(s.InjectionWarnings) > 0 {
		fmt.Fprintf(&b, "[SECURITY WARNING: suspected prompt injection (%s)]\n", strings.Join(s.InjectionWarnings, ", "))
	}
	if s.PageReplaced {
		b.WriteString("[page replaced — full snapshot]\n")
	}
	if s.Title != "" {
		b.WriteString(s.Title)
		b.WriteByte('\n')
	}
	if s.URL != "" {
		b.WriteString(s.URL)
		b.WriteByte('\n')
	}
	for _, n := range s.Nodes {
		if mem, ok := s.Memoized[n.Ref]; ok {
			b.WriteString(strings.Repeat("  ", n.Depth))
			label := mem.Role
			if mem.Name != "" {
				label += " " + fmt.Sprintf("%q", mem.Name)
			}
			fmt.Fprintf(&b, "%s %s unchanged (cache %q)\n", mem.Ref, label, mem.Hash)
			continue
		}

		b.WriteString(strings.Repeat("  ", n.Depth))
		fmt.Fprintf(&b, "%s %s", n.Ref, n.Role)
		if n.Name != "" {
			fmt.Fprintf(&b, " %q", n.Name)
		}
		if n.Value != "" && n.Value != n.Name {
			fmt.Fprintf(&b, " value=%q", n.Value)
		}
		if n.Href != "" {
			fmt.Fprintf(&b, " [href=%s]", n.Href)
		}
		for _, p := range n.Props {
			fmt.Fprintf(&b, " [%s]", p)
		}
		b.WriteByte('\n')

		if s.Elided != nil {
			if count := s.Elided[n.Ref]; count > 0 {
				b.WriteString(strings.Repeat("  ", n.Depth+1))
				fmt.Fprintf(&b, "[+ %d more — snapshot --ref %s]\n", count, n.Ref)
			}
		}
	}
	if s.Truncated && s.TotalNodes > len(s.Nodes) {
		fmt.Fprintf(&b, "truncated: %d of %d nodes (use --full / --ref to drill in)\n", s.TotalNodes-len(s.Nodes), s.TotalNodes)
	}
	return b.String()
}
