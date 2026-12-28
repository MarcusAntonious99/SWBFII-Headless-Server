package server

import (
	"cmp"
	"errors"
	"fmt"
	"strings"

	"swbf2server/internal/rcon"
	"swbf2server/internal/store"
)

// Award is something the award commands accept: one of the nine that can be
// earned in a match, or a choice that depends on the player's class.
type Award struct {
	Key  string // what people type
	code string // what the plugin calls it
	name string // as in "Mark has Guardian"
}

const (
	ClassWeapon = "weapon"
	AllAwards   = "all"
)

var awards = []Award{
	{ClassWeapon, "weapon", "the award weapon of their class"},
	{AllAwards, "all", "all awards that work for their class"},
	{"gunslinger", "0", "Gunslinger"},
	{"frenzy", "1", "Frenzy"},
	{"demolition", "2", "Demolition"},
	{"technician", "3", "Technician"},
	{"marksman", "4", "Marksman"},
	{"regulator", "5", "Regulator"},
	{"endurance", "6", "Endurance"},
	{"guardian", "7", "Guardian"},
	{"war hero", "8", "War Hero"},
	{"warhero", "8", "War Hero"},
}

// FindAward returns the award with that name, in any case.
func FindAward(key string) (Award, error) {
	for _, a := range awards {
		if strings.EqualFold(a.Key, key) {
			return a, nil
		}
	}
	return Award{}, fmt.Errorf("there is no award %q; use all, weapon, gunslinger, frenzy, demolition, technician, marksman, regulator, endurance, guardian or warhero", key)
}

func howLong(keep bool) string {
	if keep {
		return "until the map ends"
	}
	return "for one life"
}

// GiveWord names a gift in the admin history.
func (a Award) GiveWord(keep bool) string { return "give " + a.name + " " + howLong(keep) }

// RemoveWord names a removal there.
func (a Award) RemoveWord() string {
	if a.Key == AllAwards {
		return "remove all awards"
	}
	return "remove " + a.name
}

// Give gives a player an award for one life, or until the map ends if keep is
// set. It returns what happened, for people to read.
func (s *Server) Give(slot int, name string, a Award, keep bool) (msg string, err error) {
	err = s.onPlayer(slot, name, func(rc *rcon.Client, p PlayerInfo) error {
		cmd := fmt.Sprintf("award %d %s", slot, a.code)
		if keep {
			cmd += " map"
		}
		answer, err := rc.Command(cmd)
		if err != nil {
			return err
		}
		switch strings.TrimSpace(answer) {
		case "given":
			msg = fmt.Sprintf("%s has %s %s.", name, a.name, howLong(keep))
		case "later":
			msg = fmt.Sprintf("%s gets %s as soon as they are on foot, for this life.", name, a.name)
			if keep {
				msg = fmt.Sprintf("%s gets %s as soon as they can use it, until the map ends.", name, a.name)
				if a.Key == AllAwards {
					msg = fmt.Sprintf("%s gets %s as soon as they spawn, until the map ends.", name, a.name)
				}
			}
		case "gone":
			return ErrGone
		case "none":
			if a.Key == ClassWeapon {
				return fmt.Errorf("%s's class has no award weapon", name)
			}
			return fmt.Errorf("%s does nothing for %s's class", a.name, name)
		case "dead":
			return fmt.Errorf("%s isn't alive right now", name)
		default:
			return fmt.Errorf("the game answered %q", answer)
		}
		return nil
	})
	return msg, err
}

// Remove takes one or all awards away, given or earned.
func (s *Server) Remove(slot int, name string, a Award) (msg string, err error) {
	if a.Key == ClassWeapon {
		return "", errors.New("name the award to remove, or all")
	}
	err = s.onPlayer(slot, name, func(rc *rcon.Client, p PlayerInfo) error {
		answer, err := rc.Command(fmt.Sprintf("unaward %d %s", slot, a.code))
		if err != nil {
			return err
		}
		what := a.name
		if a.Key == AllAwards {
			what = "all awards"
		}
		switch strings.TrimSpace(answer) {
		case "taken":
			msg = fmt.Sprintf("%s loses %s.", name, what)
		case "later":
			msg = fmt.Sprintf("%s loses %s as soon as they are on foot.", name, what)
		case "gone":
			return ErrGone
		case "none":
			if a.Key == AllAwards {
				return fmt.Errorf("%s has no awards", name)
			}
			return fmt.Errorf("%s doesn't have %s", name, what)
		default:
			return fmt.Errorf("the game answered %q", answer)
		}
		return nil
	})
	return msg, err
}

// Kill kills a player who is alive. It counts like a suicide.
func (s *Server) Kill(slot int, name string) error {
	return s.onPlayer(slot, name, func(rc *rcon.Client, p PlayerInfo) error {
		answer, err := rc.Command(fmt.Sprintf("kill %d", slot))
		if err != nil {
			return err
		}
		switch strings.TrimSpace(answer) {
		case "killed":
			return nil
		case "gone":
			return ErrGone
		case "dead":
			return fmt.Errorf("%s isn't alive right now", name)
		}
		return fmt.Errorf("the game answered %q", answer)
	})
}

// cutAward takes the name of an award off the end of text. Without one it
// returns the award called otherwise.
func (s *Server) cutAward(players []PlayerInfo, text, otherwise string) (string, Award) {
	for _, a := range awards {
		if rest, ok := s.cutLast(players, text, a.Key); ok {
			return rest, a
		}
	}
	a, _ := FindAward(otherwise)
	return text, a
}

// awardChat answers "!award [PLAYER] [AWARD] [map]". Without a player it is for
// the speaker, and without an award it gives the weapon of their class.
func (s *Server) awardChat(speaker, rest string) (string, error) {
	u, err := s.speaker(speaker, store.PermGrant)
	if err != nil {
		return "", err
	}
	players := s.Players()
	rest, keep := s.cutLast(players, rest, "map")
	name, a := s.cutAward(players, rest, ClassWeapon)
	p, err := s.onePlayer(players, cmp.Or(name, speaker))
	if err != nil {
		return "", err
	}
	msg, err := s.Give(p.Slot, p.Name, a, keep)
	if err == nil {
		s.st.AddAudit(u.Name, a.GiveWord(keep), p.Name, "typed in game chat")
	}
	return msg, err
}

// unawardChat answers "!unaward [PLAYER] [AWARD]". Without an award it removes
// all of them.
func (s *Server) unawardChat(speaker, rest string) (string, error) {
	u, err := s.speaker(speaker, store.PermGrant)
	if err != nil {
		return "", err
	}
	players := s.Players()
	name, a := s.cutAward(players, rest, AllAwards)
	p, err := s.onePlayer(players, cmp.Or(name, speaker))
	if err != nil {
		return "", err
	}
	msg, err := s.Remove(p.Slot, p.Name, a)
	if err == nil {
		s.st.AddAudit(u.Name, a.RemoveWord(), p.Name, "typed in game chat")
	}
	return msg, err
}

// killChat answers "!kill PLAYER".
func (s *Server) killChat(speaker, name string) (string, error) {
	u, err := s.speaker(speaker, store.PermKill)
	if err != nil {
		return "", err
	}
	if name == "" {
		return "", errors.New("say who, as in !kill PLAYER")
	}
	p, err := s.onePlayer(s.Players(), name)
	if err != nil {
		return "", err
	}
	if err := s.Kill(p.Slot, p.Name); err != nil {
		return "", err
	}
	s.st.AddAudit(u.Name, "kill", p.Name, "typed in game chat")
	return p.Name + " was killed by the server.", nil
}
