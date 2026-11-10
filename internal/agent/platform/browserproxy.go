package platform

import (
	"fmt"

	"harbor/internal/proto"
)

// browserProxyServer is the proxy address pinned in Chrome and Edge policy.
// Windows' own proxy setting is not reliable for browsers (it is read per
// account and cached by background browser processes), so Harbor pins its
// proxy in the browser policy as well. The browser shows the setting as locked.
var browserProxyServer = fmt.Sprintf("127.0.0.1:%d", proto.ProxyPort)

// browserProxyBypass keeps local addresses off the proxy.
const browserProxyBypass = "<local>;localhost;127.0.0.1"
