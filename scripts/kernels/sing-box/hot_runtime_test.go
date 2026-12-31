package box_test

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/sagernet/sing-box/include"
)

func TestOpenBoxHotRuntimeRules(t *testing.T) {
	inPort, apiPort := freeTCPPort(t), freeTCPPort(t)
	api := fmt.Sprintf("http://127.0.0.1:%d", apiPort)
	echo := openboxPersistentEcho(t)
	startBox(t, include.Context(context.Background()), fmt.Sprintf(`{
		"log":{"level":"error"},
		"inbounds":[{"type":"mixed","tag":"in","listen":"127.0.0.1","listen_port":%d}],
		"outbounds":[{"type":"direct","tag":"direct"}],
		"dns":{"servers":[{"type":"local","tag":"dns-direct"}],"rules":[]},
		"route":{"final":"direct","rules":[]},
		"experimental":{"clash_api":{"external_controller":"127.0.0.1:%d","secret":"s"}}
	}`, inPort, apiPort))
	waitAPI(t, api)
	code, body := apiGet(t, api, "/openbox/runtime")
	if code != 200 || !strings.Contains(string(body), `"rules":1`) {
		t.Fatalf("runtime capability: %d %s", code, body)
	}
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", inPort), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", echo, echo)
	reader := bufio.NewReader(conn)
	status, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(status, "200") {
		t.Fatalf("establish persistent connection: %q %v", status, err)
	}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
	}
	if greeting, err := reader.ReadString('\n'); err != nil || greeting != "hello\n" {
		t.Fatalf("echo greeting: %q %v", greeting, err)
	}
	alive := func() {
		t.Helper()
		if _, err := conn.Write([]byte("x")); err != nil {
			t.Fatalf("existing connection interrupted: %v", err)
		}
		one := make([]byte, 1)
		if _, err := io.ReadFull(reader, one); err != nil || one[0] != 'x' {
			t.Fatalf("existing connection interrupted: %q %v", one, err)
		}
	}
	alive()
	for i := 0; i < 20; i++ {
		routes := `[]`
		if i%2 == 0 {
			routes = `[{"ip_cidr":["127.0.0.1/32"],"action":"reject"}]`
		}
		dns := fmt.Sprintf(`[{"domain":["hot.example"],"action":"predefined","answer":["hot.example. 60 IN A 192.0.2.%d"]}]`, i+1)
		code, response := putOutbounds(t, api, fmt.Sprintf(`{"runtime":{"routeRules":%s,"dnsRules":%s}}`, routes, dns))
		if code != 200 || !strings.Contains(response, `"runtime":true`) || !strings.Contains(response, `"directAnswerManaged":true`) {
			t.Fatalf("update %d: %d %s", i, code, response)
		}
		// New connections use the new rules; a live stream remains usable even
		// when its destination is now rejected for new connections.
		alive()
		err := dialThroughMixed(inPort, echo)
		if (i%2 == 0) != (err != nil) {
			t.Fatalf("new route %d: %v", i, err)
		}
		code, answer := apiGet(t, api, "/dns/query?name=hot.example&type=A")
		if code != 200 || !strings.Contains(string(answer), fmt.Sprintf("192.0.2.%d", i+1)) {
			t.Fatalf("new DNS rule %d: %d %s", i, code, answer)
		}
		if code, _ := apiGet(t, api, "/rules"); code != 200 {
			t.Fatal("rule inspection failed during hot updates")
		}
	}
	// Invalid rules are rejected before creating even a valid new outbound.
	code, response := putOutbounds(t, api, `{"outbounds":[{"tag":"must-not-exist","type":"direct"}],"runtime":{"routeRules":[{"domain_regex":["["],"outbound":"direct"}],"dnsRules":[]}}`)
	if code != 409 || proxyExists(t, api, "must-not-exist") {
		t.Fatalf("invalid update mutated the running instance: %d %s", code, response)
	}
	code, response = putOutbounds(t, api, `{"runtime":{"routeRules":[],"dnsRules":[{"domain_regex":["["],"server":"dns-direct"}]}}`)
	if code != 409 || strings.Contains(response, `"directAnswerManaged":true`) {
		t.Fatalf("bad DNS update was not rejected: %d %s", code, response)
	}
	alive()
	code, answer := apiGet(t, api, "/dns/query?name=hot.example&type=A")
	if code != 200 || !strings.Contains(string(answer), "192.0.2.20") {
		t.Fatalf("old DNS rules lost after rejection: %d %s", code, answer)
	}
	// A new rule may reference a target created in the same request. Removing
	// that target later must publish replacement rules before deleting it.
	code, response = putOutbounds(t, api, `{"outbounds":[{"tag":"hot-target","type":"direct"}],"runtime":{"routeRules":[{"ip_cidr":["127.0.0.1/32"],"outbound":"hot-target"}],"dnsRules":[]}}`)
	if code != 200 || !proxyExists(t, api, "hot-target") {
		t.Fatalf("combined rules and new target: %d %s", code, response)
	}
	if err := dialThroughMixed(inPort, echo); err != nil {
		t.Fatalf("new rule could not use its new target: %v", err)
	}
	code, response = putOutbounds(t, api, `{"remove":["hot-target"],"runtime":{"routeRules":[],"dnsRules":[]}}`)
	if code != 200 || proxyExists(t, api, "hot-target") {
		t.Fatalf("clear rules and remove target: %d %s", code, response)
	}
	alive()
}

func openboxPersistentEcho(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = conn.Write([]byte("hello\n"))
				_, _ = io.Copy(conn, conn)
			}(conn)
		}
	}()
	return listener.Addr().String()
}
