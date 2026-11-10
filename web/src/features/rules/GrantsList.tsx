import { useState } from "react";
import { api } from "../../api/client";
import type { Overview, Profile } from "../../api/types";
import { clock, dateTime, dayKey } from "../../lib/fmt";
import { invalidate, optimistic, setCache } from "../../lib/store";
import { errorText, toast } from "../../lib/toast";
import { Button } from "../../ui/Button";
import "./rules.css";

/** "Always", "Today" when the grant ends with the day, otherwise "Until 18:30". */
function untilLabel(until: number): string {
  if (until === 0) return "Always";
  const endsWithDay = dayKey(until + 90_000) !== dayKey(until) || dayKey(until - 1_000) !== dayKey(until);
  if (endsWithDay) return "Today";
  return dayKey(until) === dayKey(Date.now()) ? `Until ${clock(until)}` : `Until ${dateTime(until)}`;
}

export function GrantsList({ profile }: { profile: Profile }) {
  const [busy, setBusy] = useState<string | null>(null);

  const revoke = async (host: string) => {
    setBusy(host);
    const without = (p: Profile): Profile => ({ ...p, grants: p.grants.filter((g) => g.host !== host) });
    try {
      const saved = await optimistic<Profile, Profile>(`profile:${profile.id}`, without, () =>
        optimistic<Overview, Profile>(
          "overview",
          (o) => ({ ...o, profiles: o.profiles.map((c) => (c.profile.id === profile.id ? { ...c, profile: without(c.profile) } : c)) }),
          () => api.revokeGrant(profile.id, host),
        ),
      );
      setCache<Profile>(`profile:${profile.id}`, () => saved);
      invalidate("overview");
      invalidate("profiles");
    } catch (err) {
      toast.error(errorText(err));
    } finally {
      setBusy(null);
    }
  };

  if (profile.grants.length === 0) return <p className="rules-empty caption">Nothing is allowed for now.</p>;

  return (
    <ul className="rules-grants">
      {profile.grants.map((g) => (
        <li key={g.host} className="rules-grant">
          <span className="row-main">
            <span className="row-title mono">{g.host}</span>
            <span className="row-detail">{untilLabel(g.until)}</span>
          </span>
          <Button size="sm" loading={busy === g.host} onClick={() => void revoke(g.host)} aria-label={`Revoke access to ${g.host}`}>
            Revoke
          </Button>
        </li>
      ))}
    </ul>
  );
}
