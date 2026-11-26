package core

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Jeffiston/V-Chat/internal/identity"
	"github.com/Jeffiston/V-Chat/internal/p2p"
	"github.com/Jeffiston/V-Chat/internal/store"
)

// CreateGroup creates a group with the given members (the creator is added
// automatically and becomes the admin).
func (s *Service) CreateGroup(name string, members []string) (*GroupView, error) {
	name = cleanGroupName(name)
	if name == "" {
		return nil, ErrBadRequest
	}
	ms, err := s.knownPeers(members)
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	g := store.Group{
		ID: identity.RandomID(), Name: name, Members: append([]string{s.id.ID}, ms...), Admins: []string{s.id.ID},
		Version: 1, CreatedBy: s.id.ID, CreatedAt: now, UpdatedBy: s.id.ID, UpdatedAt: now,
	}
	if err := s.st.PutGroup(g); err != nil {
		return nil, err
	}
	s.recordGroupChange(s.id.ID, nil, &g)
	if err := s.sendGroupState(&g, g.Members); err != nil {
		return nil, err
	}
	return s.groupView(&g), nil
}

// GroupUpdate is a change requested by an admin.
type GroupUpdate struct {
	Name   *string  `json:"name"`
	Add    []string `json:"add"`
	Remove []string `json:"remove"`
}

// UpdateGroup renames a group and/or adds and removes members (admins only).
func (s *Service) UpdateGroup(id string, u GroupUpdate) (*GroupView, error) {
	cur, err := s.st.Group(id)
	if err != nil {
		return nil, err
	}
	if cur == nil {
		return nil, ErrUnknownConv
	}
	if !cur.HasMember(s.id.ID) {
		return nil, ErrNotMember
	}
	if !cur.IsAdmin(s.id.ID) {
		return nil, ErrNotAdmin
	}
	g := cloneGroup(cur)
	if u.Name != nil {
		n := cleanGroupName(*u.Name)
		if n == "" {
			return nil, ErrBadRequest
		}
		g.Name = n
	}
	add, err := s.knownPeers(u.Add)
	if err != nil {
		return nil, err
	}
	for _, m := range add {
		if !g.HasMember(m) {
			g.Members = append(g.Members, m)
		}
	}
	for _, m := range u.Remove {
		if m == s.id.ID {
			return nil, fmt.Errorf("%w: use leave to remove yourself", ErrBadRequest)
		}
		g.Members = without(g.Members, m)
		g.Admins = without(g.Admins, m)
	}
	if sameGroup(cur, g) {
		return s.groupView(cur), nil
	}
	s.bump(g)
	if err := s.st.PutGroup(*g); err != nil {
		return nil, err
	}
	s.recordGroupChange(s.id.ID, cur, g)
	if err := s.sendGroupState(g, union(cur.Members, g.Members)); err != nil {
		return nil, err
	}
	return s.groupView(g), nil
}

// LeaveGroup removes the local user from a group.
func (s *Service) LeaveGroup(id string) error {
	cur, err := s.st.Group(id)
	if err != nil {
		return err
	}
	if cur == nil {
		return ErrUnknownConv
	}
	if !cur.HasMember(s.id.ID) {
		return ErrNotMember
	}
	g := cloneGroup(cur)
	g.Members = without(g.Members, s.id.ID)
	g.Admins = successorAdmins(without(g.Admins, s.id.ID), g.Members)
	s.bump(g)
	if err := s.st.PutGroup(*g); err != nil {
		return err
	}
	s.recordGroupChange(s.id.ID, cur, g)
	return s.sendGroupState(g, cur.Members)
}

func (s *Service) bump(g *store.Group) {
	g.Version++
	g.UpdatedBy = s.id.ID
	g.UpdatedAt = time.Now().UnixMilli()
}

func (s *Service) sendGroupState(g *store.Group, to []string) error {
	var peers []string
	for _, m := range to {
		if m != s.id.ID {
			peers = append(peers, m)
		}
	}
	return s.enqueue(peers, "", envelope{Type: "group", Name: s.cfg.Get().Name, Group: g})
}

// receiveGroup applies a group state received from a peer.
func (s *Service) receiveGroup(from p2p.Sender, g store.Group) error {
	if !identity.ValidID(g.ID) {
		return errors.New("invalid group id")
	}
	g.Name = cleanGroupName(g.Name)
	if g.Name == "" {
		g.Name = "Group"
	}
	g.Members = validIDs(g.Members)
	g.Admins = intersect(validIDs(g.Admins), g.Members)

	cur, err := s.st.Group(g.ID)
	if err != nil {
		return err
	}
	if cur != nil {
		newer := g.Version > cur.Version ||
			(g.Version == cur.Version && (g.UpdatedAt > cur.UpdatedAt || (g.UpdatedAt == cur.UpdatedAt && g.UpdatedBy > cur.UpdatedBy)))
		if !newer {
			return nil
		}
	}
	if cur == nil || !cur.HasMember(s.id.ID) {
		// A group we have never heard of, or one we are being re-added to
		// (our copy is stale): it must come from one of its admins and
		// include us.
		if !g.IsAdmin(from.ID) || !g.HasMember(s.id.ID) {
			s.logf("ignoring group %s from %s: not an admin or we are not a member", g.ID[:8], from.ID[:8])
			return nil
		}
	} else {
		switch {
		case cur.IsAdmin(from.ID) && cur.HasMember(from.ID):
			// Admins may change anything. Keep at least one admin.
			g.Admins = successorAdmins(g.Admins, g.Members)
		case isLeave(cur, &g, from.ID):
			// Anyone may leave; admin succession is computed locally.
			g.Admins = successorAdmins(without(cur.Admins, from.ID), g.Members)
		default:
			s.logf("ignoring unauthorized change of group %s by %s", g.ID[:8], from.ID[:8])
			return nil
		}
	}
	g.UpdatedBy = from.ID
	if err := s.st.PutGroup(g); err != nil {
		return err
	}
	s.recordGroupChange(from.ID, cur, &g)
	return nil
}

// recordGroupChange adds system notices describing the change, publishes it
// and notifies the user when they were added.
func (s *Service) recordGroupChange(actor string, old, g *store.Group) {
	conv := GroupConv(g.ID)
	who := s.nameOf(actor, true)
	self := s.id.ID
	if old == nil {
		s.addSystem(conv, fmt.Sprintf("%s created the group “%s”", s.nameOf(g.CreatedBy, true), g.Name))
		if actor != self {
			s.addSystem(conv, fmt.Sprintf("%s added you", who))
			s.notifyGroup(g, fmt.Sprintf("%s added you to “%s”", s.nameOf(actor, false), g.Name))
		}
	} else {
		if old.Name != g.Name {
			s.addSystem(conv, fmt.Sprintf("%s renamed the group to “%s”", who, g.Name))
		}
		for _, m := range g.Members {
			if !old.HasMember(m) {
				if m == self {
					s.addSystem(conv, fmt.Sprintf("%s added you", who))
					s.notifyGroup(g, fmt.Sprintf("%s added you to “%s”", s.nameOf(actor, false), g.Name))
				} else {
					s.addSystem(conv, fmt.Sprintf("%s added %s", who, s.nameOf(m, false)))
				}
			}
		}
		for _, m := range old.Members {
			if g.HasMember(m) {
				continue
			}
			switch {
			case m == actor:
				s.addSystem(conv, fmt.Sprintf("%s left", who))
			case m == self:
				s.addSystem(conv, fmt.Sprintf("%s removed you", who))
			default:
				s.addSystem(conv, fmt.Sprintf("%s removed %s", who, s.nameOf(m, false)))
			}
		}
	}
	s.Bus.Publish(Event{Type: "group", Data: s.groupView(g)})
}

func (s *Service) notifyGroup(g *store.Group, text string) {
	if !s.cfg.Get().Notifications || s.uiWatching(GroupConv(g.ID)) {
		return
	}
	n := s.notif()
	go n.Notify("V-Chat", text)
}

// knownPeers validates a list of peer IDs (excluding self, de-duplicated).
func (s *Service) knownPeers(ids []string) ([]string, error) {
	var out []string
	seen := map[string]bool{s.id.ID: true}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		if !identity.ValidID(id) {
			return nil, ErrBadRequest
		}
		p, err := s.st.Peer(id)
		if err != nil {
			return nil, err
		}
		if p == nil {
			return nil, fmt.Errorf("%w: unknown user %s", ErrBadRequest, id)
		}
		out = append(out, id)
	}
	return out, nil
}

// isLeave reports whether next differs from cur only by actor leaving.
func isLeave(cur, next *store.Group, actor string) bool {
	if !cur.HasMember(actor) || next.HasMember(actor) || next.Name != cur.Name {
		return false
	}
	return sameSet(without(cur.Members, actor), next.Members)
}

// successorAdmins keeps admins that are still members; if none remain the
// first remaining member becomes admin (deterministic on every node).
func successorAdmins(admins, members []string) []string {
	admins = intersect(admins, members)
	if len(admins) == 0 && len(members) > 0 {
		admins = []string{members[0]}
	}
	return admins
}

func cleanGroupName(n string) string {
	return limit(strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, n)), 64)
}

func cloneGroup(g *store.Group) *store.Group {
	c := *g
	c.Members = append([]string(nil), g.Members...)
	c.Admins = append([]string(nil), g.Admins...)
	return &c
}

func sameGroup(a, b *store.Group) bool {
	return a.Name == b.Name && sameSet(a.Members, b.Members) && sameSet(a.Admins, b.Admins)
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	m := map[string]bool{}
	for _, x := range a {
		m[x] = true
	}
	for _, x := range b {
		if !m[x] {
			return false
		}
	}
	return true
}

func without(list []string, x string) []string {
	out := make([]string, 0, len(list))
	for _, v := range list {
		if v != x {
			out = append(out, v)
		}
	}
	return out
}

func union(a, b []string) []string {
	out := append([]string(nil), a...)
	for _, x := range b {
		if !contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

func intersect(a, b []string) []string {
	var out []string
	for _, x := range a {
		if contains(b, x) && !contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

func validIDs(ids []string) []string {
	var out []string
	for _, id := range ids {
		if identity.ValidID(id) && !contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
