package install

// Windows starts only the services listed under the SafeBoot key when it boots
// into Safe Mode. Without an entry the agent does not run there and a child who
// restarts into Safe Mode has an unfiltered computer. "Minimal" is plain Safe
// Mode and "Network" is Safe Mode with Networking. The key's default value
// must be the text below.
const (
	safeBootRoot  = `SYSTEM\CurrentControlSet\Control\SafeBoot`
	safeBootValue = "Service"
)

// safeBootKeys are the registry keys, below HKEY_LOCAL_MACHINE, that make
// Windows start the named service in Safe Mode.
func safeBootKeys(service string) []string {
	return []string{
		safeBootRoot + `\Minimal\` + service,
		safeBootRoot + `\Network\` + service,
	}
}
