package server

import (
	"strings"
	"testing"
)

func TestInfo(t *testing.T) {
	c := connect(t)
	c.expect("SET a 1", "OK")
	info, _ := c.do("INFO").(string)
	for _, want := range []string{"# Server\r\n", "connected_clients:1\r\n", "db0:keys=1,expires=0"} {
		if !strings.Contains(info, want) {
			t.Errorf("INFO does not contain %q:\n%s", want, info)
		}
	}
	if info, _ := c.do("INFO", "keyspace").(string); strings.Contains(info, "# Server") {
		t.Errorf("INFO keyspace has too much:\n%s", info)
	}
	c.expect("CONFIG GET append*", array("appendfsync", "everysec", "appendonly", "no"))
}
