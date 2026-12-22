package cli

import (
	"fmt"
	"io"
)

// handoffBaseURLEnv is the broker's handoff_base_url config field (the
// scaffolded login broker reads it): the origin the sign-in handoff's
// authorize_url and sign-in redirect point at.
const handoffBaseURLEnv = "HANDOFF_BASE_URL"

// applyDeviceHandoffBase points the sign-in handoff at the device-reachable
// API origin when --device-host is in effect.
//
// A native app signs in through the system browser on the DEVICE, which must
// reach the page that shows the sign-in and consent screens: the broker's own
// origin (the built-in pages) at the device host, not localhost. The identity
// provider is not involved in the device's requests (the broker talks to it
// server-side), so its issuer stays where it is. Only the host workloads that
// run an identity's native_broker application get the value, and only where
// the author set none. It reports the workloads it set, for the run summary.
func applyDeviceHandoffBase(e *KCLEntities, targets []string, deviceHost string) []string {
	if e == nil || deviceHost == "" || !targetsNativeFrontend(e, targets) {
		return nil
	}
	id := hostIdentity(e)
	if id == nil {
		return nil
	}
	var set []string
	for _, a := range id.Applications {
		if a.Kind != "native_broker" {
			continue
		}
		for i := range e.Workloads {
			w := &e.Workloads[i]
			if w.Name != a.Workload || !w.OnRuntime(RuntimeHost) || w.Runtime.Host == nil {
				continue
			}
			port := w.HostPort()
			if port <= 0 || w.HostEnv()[handoffBaseURLEnv] != "" {
				continue
			}
			origin, err := advertisedAPIOrigin(fmt.Sprintf("http://localhost:%d", port), deviceHost)
			if err != nil {
				continue
			}
			if w.Runtime.Host.LaunchEnv == nil {
				w.Runtime.Host.LaunchEnv = map[string]string{}
			}
			w.Runtime.Host.LaunchEnv[handoffBaseURLEnv] = origin
			set = append(set, w.Name)
		}
	}
	return set
}

// describeDeviceHandoffBase is the launch line for applyDeviceHandoffBase.
func describeDeviceHandoffBase(w io.Writer, e *KCLEntities, set []string) {
	for _, name := range set {
		for _, wl := range e.Workloads {
			if wl.Name == name {
				fmt.Fprintf(w, "[up] %s: native sign-in opens %s in the device's browser (%s, from --%s)\n",
					name, wl.HostEnv()[handoffBaseURLEnv], handoffBaseURLEnv, deviceHostFlag)
			}
		}
	}
}
