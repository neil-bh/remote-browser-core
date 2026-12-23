package main

import buildcfg "rbvcontrol/build"

// How user-facing text names the agent (brand.json's agentName). The journey's stored values stay "agent" and "you".
func agent() string      { return buildcfg.Current.Agent() }
func agentStart() string { return buildcfg.Current.AgentStart() }
