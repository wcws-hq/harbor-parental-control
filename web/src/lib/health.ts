import type { Health } from "../api/types";

/** True when the agent says app and game blocking (the DNS filter) is not active. */
export function dnsDown(health: Health | undefined): boolean {
  return health !== undefined && !health.dnsOk;
}

/** Human readable problems for a computer. Prefers the agent's own wording. */
export function healthProblems(health: Health | undefined): string[] {
  if (!health) return [];
  const issues = dnsDown(health) ? health.issues.slice(1) : health.issues;
  if (issues.length > 0) return issues;
  if (dnsDown(health) && health.issues.length > 0) return [];
  const out: string[] = [];
  if (!health.proxyOk) out.push("The filtering proxy is not running");
  if (!health.caOk) out.push("The security certificate is not trusted");
  if (!health.helperOk) out.push("The helper for signed-in users is not running");
  return out;
}
