package hm

// bossState is what Home and Settings show for the boss chat: the state words, the chip tone and why.
type bossState struct{ Text, Tone, Reason string }

// bossState is the one answer both pages render. A live terminal wins over every stored flag.
func (s *obsServer) bossState() bossState {
	term := s.agentTerm(BossName)
	on := s.r.bossOn()
	switch {
	case term == "live" && on:
		return bossState{"Running", "ok", "Its terminal is live in the Herdr tab."}
	case term == "live":
		return bossState{"Running", "ok", "Its terminal is live, but the boss is turned off."}
	case !on:
		return bossState{"Off", "", "Nothing starts it until you do."}
	}
	if _, _, err := s.r.bossModel(); err != nil {
		return bossState{"Not configured", "warn", err.Error()}
	}
	why := "The daemon opens it on its next pass."
	switch lost := s.r.Store.Meta("boss_lost"); {
	case lost != "":
		why = "Lost since " + lost + " (restart limit); run `hivemill boss start`."
	case s.r.Store.Meta("boss_trust") != "":
		why = "Stopped at the workspace trust prompt; trust the folder, then run `hivemill boss start`."
	case term == "unknown":
		return bossState{"Unknown", "warn", "hc cannot list terminals here."}
	case s.r.Store.Meta("boss_skip") != "":
		why = "Not opened: " + s.r.Store.Meta("boss_skip")
	}
	return bossState{"Not running", "warn", why}
}
