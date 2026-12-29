package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// Only the door may have the key of the model, and the agent may reach only the shop
// and the door. Nothing but these files makes it so.
func TestOnlyTheDoorHasTheKey(t *testing.T) {
	read := func(path string) string {
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(text)
	}
	// What compose.yaml says about a name: the service, and then the network.
	named := func(name string) []string {
		return regexp.MustCompile(`(?m)^  `+name+`:\n(?:    .*\n)+`).FindAllString(read("compose.yaml"), -1)
	}
	agent, door, cluster := named("agent"), named("door"), "deploy/kubernetes/helper/"
	network := read(cluster + "network.yaml")
	if len(agent) != 2 || len(door) != 1 {
		t.Fatalf("compose.yaml has %d agents and %d doors", len(agent), len(door))
	}
	for _, test := range []struct {
		where, text, has string
		want             bool
	}{
		{"compose.yaml without the door", strings.Replace(read("compose.yaml"), door[0], "", 1), "MODEL_KEY:", false},
		{"the agent in compose.yaml", agent[0], "env_file", false},
		{"the agent in compose.yaml", agent[0], "\n      MODEL_URL: http://door:8090\n", true},
		{"the agent in compose.yaml", agent[0], "\n    networks: [agent]\n", true},
		{"the shop in compose.yaml", named("shop")[0], "\n    networks: [default, agent]\n", true},
		{"the storefront in compose.yaml", named("storefront")[0], "networks:", false},
		{"the network of the agent", agent[1], "internal: true", true},
		{"the network of the agent", agent[1], `inhibit_ipv4: "true"`, true},
		{"the door in compose.yaml", door[0], "command: [door]", true},
		{"the door in compose.yaml", door[0], "\n    networks: [agent, model]\n", true},
		{"both in compose.yaml", agent[0] + door[0], "ports:", false},
		{"agent.yaml", read(cluster + "agent.yaml"), "MODEL_KEY", false},
		{"agent.yaml", read(cluster + "agent.yaml"), "envFrom:", false},
		{"agent.yaml", read(cluster + "agent.yaml"), "{name: MODEL_URL, value: http://mushop-door}", true},
		{"door.yaml", read(cluster + "door.yaml"), "args: [door]", true},
		{"network.yaml", network, "name: mushop-agent}\n  policyTypes: [Ingress, Egress]\n", true},
		{"network.yaml", network, `name: mushop-door}
  policyTypes: [Ingress]
  ingress:
    - from:
        - podSelector:
            matchLabels: {app.kubernetes.io/name: mushop-agent}
`, true},
		{"network.yaml", network, "{}", false}, // a rule that allows everything
		{"kustomization.yaml", read(cluster + "kustomization.yaml"), "\n  - door.yaml\n  - network.yaml\n", true},
	} {
		if strings.Contains(test.text, test.has) != test.want {
			t.Errorf("%s: %q should be there: %t", test.where, strings.TrimSpace(test.has), test.want)
		}
	}
}
