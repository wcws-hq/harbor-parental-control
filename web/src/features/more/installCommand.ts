// The only place that knows how the Harbor installer is invoked (cmd/setup).
export type InstallOs = "windows" | "darwin";

/** Run on the computer, in the folder the installer archive was extracted to, with administrator rights. */
export function installCommand(os: InstallOs, serverUrl: string, code: string): string {
  const server = serverUrl.replace(/\/+$/, "");
  const args = `install --server ${server} --code ${code}`;
  return os === "windows" ? `.\\harbor-setup.exe ${args}` : `sudo ./harbor-setup ${args}`;
}

/** macOS marks files downloaded in a browser as quarantined; this lets the installer run. */
export const MAC_UNQUARANTINE = "sudo xattr -dr com.apple.quarantine .";
