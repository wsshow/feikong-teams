package remote

import "testing"

func TestServiceDecisions(t *testing.T) {
	rules := []ServiceRule{
		{Host: "production", Unit: "api-*.service", Action: "reload", Decision: ServiceConfirm},
		{Host: "*", Unit: "api-db.service", Action: "*", Decision: ServiceManual},
	}
	for _, tc := range []struct {
		host, name, canonical, action string
		want                          ServiceDecision
	}{
		{"stage", "api-web.service", "api-web.service", "reload", ServiceDirect},
		{"production", "site.service", "api-web.service", "reload", ServiceConfirm},
		{"production", "api-web.service", "app.service", "reload", ServiceConfirm},
		{"production", "site.service", "api-db.service", "reload", ServiceManual},
		{"stage", "app.service", "app.service", "start", ServiceDirect},
		{"stage", "sshd.service", "ssh.service", "reload", ServiceConfirm},
		{"stage", "alias.service", "nftables.service", "start", ServiceConfirm},
		{"stage", "app.service", "app.service", "signal-HUP", ServiceConfirm},
		{"stage", "app.service", "app.service", "try-restart", ServiceConfirm},
		{"stage", "maintenance.service", "systemd-poweroff.service", "start", ServiceManual},
	} {
		if got := DecideService(rules, tc.host, tc.name, tc.canonical, tc.action); got != tc.want {
			t.Errorf("%+v: %v", tc, got)
		}
	}
	rules[0], rules[1] = rules[1], rules[0]
	if got := DecideService(rules, "production", "site.service", "api-db.service", "reload"); got != ServiceManual {
		t.Fatal("rule order weakened decision")
	}
}

func TestCommandPolicyInputs(t *testing.T) {
	for _, cmd := range []string{"systemctl is-active --all", "systemctl is-enabled *.service", "systemctl is-active app.service; id", "shutdown", "systemctl reboot"} {
		if _, ok := DiagnosticCommand(cmd); ok {
			t.Fatalf("accepted %q", cmd)
		}
	}
	for _, unit := range []string{"systemd-poweroff.service", "systemd-reboot.service", "reboot.target", "app@.service"} {
		if _, ok := ServiceCommand("start", unit); ok {
			t.Fatalf("accepted service %q", unit)
		}
		if _, ok := ServiceSignal(unit, "TERM"); ok {
			t.Fatalf("accepted signal to %q", unit)
		}
	}
}
