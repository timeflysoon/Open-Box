package config

import (
	"strings"
	"testing"
)

func TestBuildDetailedSkipsMihomoOnlyNodes(t *testing.T) {
	mq := `{"tag":"MQ","type":"masque","server":"mq.example.com","server_port":443,"fields":{"private_key":"priv","public_key":"pub","ip":"10.0.0.2"}}`
	res := bhMust(t, `{"nodes":[`+sk("A", "s1.example.com", 1)+`,`+mq+`],"userGroups":[{"id":"s","name":"S","members":["A","MQ"]}],"profile":{"dns":{}}}`)
	out := bhOutbounds(t, res)
	if strings.Contains(out, `"tag":"MQ"`) || strings.Contains(out, `"type":"masque"`) {
		t.Fatalf("masque node should be filtered from sing-box config: %s", out)
	}
	if !strings.Contains(out, `"tag":"A"`) {
		t.Fatalf("normal node missing: %s", out)
	}
}
