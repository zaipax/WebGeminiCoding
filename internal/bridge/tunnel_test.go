package bridge

import (
	"context"
	"strings"
	"testing"
)

func TestTunnelGeneratedConfiguration(t *testing.T) {
	c := DefaultConfig()
	c.PublicURL = "https://test.ngrok.app"
	c.Tunnel.NgrokToken = "test-secret"
	name, data, e := TunnelFile(c)
	if e != nil || name != "ngrok.yml" || !strings.Contains(data, "version: 3") || !strings.Contains(data, "http://127.0.0.1:8765") || strings.Contains(data, "8766") {
		t.Fatalf("ngrok config: %s %v", data, e)
	}
	c.Tunnel.Provider = "frp"
	c.Tunnel.Server = "frp.example.com"
	c.Tunnel.Cert = `C:\certs\cert.pem`
	c.Tunnel.Key = `C:\certs\key.pem`
	c.Tunnel.FRPToken = "frp-secret"
	name, data, e = TunnelFile(c)
	if e != nil || name != "frpc.toml" || !strings.Contains(data, `type = "https2http"`) || !strings.Contains(data, `customDomains = ["test.ngrok.app"]`) || strings.Contains(data, "8766") {
		t.Fatalf("frp config: %s %v", data, e)
	}
	c.PublicURL = ""
	if _, _, e = TunnelFile(c); e == nil {
		t.Fatal("missing public URL accepted")
	}
}
func TestTunnelDoesNotLaunchUnrelatedProgramAndRedactsLogs(t *testing.T) {
	a := fixture(t)
	c := a.Store.Config()
	c.Tunnel.Executable = "/bin/bash"
	c.Tunnel.NgrokToken = "private-token"
	if e := a.Store.Update(c); e != nil {
		t.Fatal(e)
	}
	if e := a.Tunnel.Start(context.Background(), a.Store); e == nil {
		t.Fatal("unrelated program started")
	}
	a.Tunnel.status.Log = "failure private-token " + a.Store.Secrets().Bearer
	status := a.Tunnel.Status(a.Store)
	if strings.Contains(status.Log, "private-token") || strings.Contains(status.Log, a.Store.Secrets().Bearer) {
		t.Fatal("tunnel log leaked secrets")
	}
}
