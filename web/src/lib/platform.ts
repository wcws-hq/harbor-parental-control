/** What the person is holding: a computer Harbor can be installed on, a phone or tablet, or something else. */
export type DeviceKind = "windows" | "mac" | "phone" | "other";

interface NavigatorWithUAData extends Navigator {
  userAgentData?: { platform?: string; mobile?: boolean };
}

export function detectDevice(nav: Navigator = navigator): DeviceKind {
  const hints = (nav as NavigatorWithUAData).userAgentData;
  const ua = nav.userAgent;
  const platform = hints?.platform ?? "";

  if (hints?.mobile || /iPhone|iPad|iPod|Android/i.test(ua) || /^(iOS|Android)$/i.test(platform)) return "phone";
  const mac = /^macOS$/i.test(platform) || /Macintosh|Mac OS X/.test(ua);
  // iPadOS Safari presents itself as a Mac but has a touch screen; no Mac does.
  if (mac && nav.maxTouchPoints > 1) return "phone";
  if (/^Windows$/i.test(platform) || /Windows/.test(ua)) return "windows";
  if (mac) return "mac";
  return "other";
}
