package sysconfig

import "testing"

// TestUfwHasSSHRule covers which `ufw status` rules count as SSH already being
// allowed. A false positive skips `ufw allow OpenSSH` and leaves sshd
// unreachable; a false negative widens a rule the user restricted on purpose.
func TestUfwHasSSHRule(t *testing.T) {
	tests := []struct {
		name string
		rule string
		want bool
	}{
		{name: "app profile", rule: "OpenSSH                    ALLOW       Anywhere", want: true},
		{name: "app profile v6", rule: "OpenSSH (v6)               ALLOW       Anywhere (v6)", want: true},
		{name: "bare port", rule: "22                         ALLOW       Anywhere", want: true},
		{name: "bare port v6", rule: "22 (v6)                    ALLOW       Anywhere (v6)", want: true},
		{name: "tcp port", rule: "22/tcp                     ALLOW       Anywhere", want: true},
		{name: "tcp port v6", rule: "22/tcp (v6)                ALLOW       Anywhere (v6)", want: true},
		{name: "verbose direction", rule: "22/tcp                     ALLOW IN    Anywhere", want: true},
		{name: "rate limited", rule: "22/tcp                     LIMIT       Anywhere", want: true},
		{name: "restricted source", rule: "22/tcp                     ALLOW       192.168.1.0/24", want: true},
		{name: "destination address", rule: "10.0.0.1 22/tcp            ALLOW       Anywhere", want: true},
		{name: "interface", rule: "22/tcp on eth0             ALLOW       Anywhere", want: true},
		{name: "port list", rule: "80,22/tcp                  ALLOW       Anywhere", want: true},
		{name: "port list leading", rule: "22,80/tcp                  ALLOW       Anywhere", want: true},
		{name: "restricted range ending at 22", rule: "20:22/tcp                  ALLOW       192.168.1.0/24", want: true},
		{name: "range around 22", rule: "20:25/tcp                  ALLOW       Anywhere", want: true},
		{name: "range in port list", rule: "80,20:25/tcp               ALLOW       Anywhere", want: true},

		{name: "no rules", rule: "", want: false},
		{name: "port 2222", rule: "2222/tcp                   ALLOW       Anywhere", want: false},
		{name: "port 2222 v6", rule: "2222/tcp (v6)              ALLOW       Anywhere (v6)", want: false},
		{name: "port 8022", rule: "8022/tcp                   ALLOW       Anywhere", want: false},
		{name: "port 10022", rule: "10022/tcp                  ALLOW       Anywhere", want: false},
		{name: "port list ending in 22", rule: "80,2222/tcp                ALLOW       Anywhere", want: false},
		{name: "udp only", rule: "22/udp                     ALLOW       Anywhere", want: false},
		{name: "udp port list", rule: "22,80/udp                  ALLOW       Anywhere", want: false},
		{name: "udp range", rule: "20:25/udp                  ALLOW       Anywhere", want: false},
		{name: "range without 22", rule: "2200:2222/tcp              ALLOW       Anywhere", want: false},
		{name: "v6 destination address", rule: "2001:db8::22 80/tcp        ALLOW       Anywhere", want: false},
		{name: "denied port", rule: "22/tcp                     DENY        Anywhere", want: false},
		{name: "rejected profile", rule: "OpenSSH                    REJECT      Anywhere", want: false},
		{name: "outbound", rule: "22/tcp                     ALLOW OUT   Anywhere", want: false},
		{name: "forwarded", rule: "22/tcp                     ALLOW FWD   Anywhere", want: false},
		{name: "source port", rule: "Anywhere                   ALLOW       10.0.0.1 22/tcp", want: false},
		{name: "denied with ALLOW in comment", rule: "22/tcp                     DENY        Anywhere                   # ALLOW later", want: false},
		{name: "comment", rule: "80/tcp                     ALLOW       Anywhere                   # not OpenSSH 22/tcp", want: false},
	}
	const header = "Status: active\n\nTo                         Action      From\n--                         ------      ----\n"
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ufwHasSSHRule(header + tt.rule + "\n"); got != tt.want {
				t.Errorf("ufwHasSSHRule(%q) = %v, want %v", tt.rule, got, tt.want)
			}
		})
	}

	t.Run("match after other rules", func(t *testing.T) {
		status := header + "2222/tcp ALLOW Anywhere\n22/tcp ALLOW Anywhere\n"
		if !ufwHasSSHRule(status) {
			t.Error("ufwHasSSHRule = false, want true when a later rule allows SSH")
		}
	})
}
