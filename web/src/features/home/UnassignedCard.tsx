import { useState } from "react";
import { UserPlus } from "@phosphor-icons/react";
import { api } from "../../api/client";
import type { Overview, UnassignedAccount } from "../../api/types";
import { invalidate, optimistic } from "../../lib/store";
import { errorText, toast } from "../../lib/toast";
import { Avatar } from "../../ui/Avatar";
import { NewChildSheet } from "../child/NewChildSheet";
import "./home.css";

export function UnassignedCard({ data }: { data: Overview }) {
  const [creatingFor, setCreatingFor] = useState<UnassignedAccount | null>(null);

  const assign = async (acc: UnassignedAccount, target: { profileId: string; label: string } | { parent: true }) => {
    const body = "parent" in target ? { profileId: null, parent: true } : { profileId: target.profileId };
    try {
      await optimistic<Overview, unknown>(
        "overview",
        (o) => ({ ...o, unassigned: o.unassigned.filter((u) => !(u.deviceId === acc.deviceId && u.user === acc.user)) }),
        () => api.assignAccount(acc.deviceId, acc.user, body),
      );
      toast.show("parent" in target ? `"${acc.user}" is now a parent account` : `"${acc.user}" belongs to ${target.label}`);
    } catch (err) {
      toast.error(errorText(err));
    } finally {
      invalidate("overview");
      invalidate("devices");
    }
  };

  return (
    <section className="home-block" aria-labelledby="home-unassigned">
      <h2 className="group-title" id="home-unassigned">
        Needs your answer
      </h2>
      <div className="unassigned">
        {data.unassigned.map((acc) => (
          <div key={`${acc.deviceId}:${acc.user}`} className="unassigned-item enter">
            <p className="unassigned-q">
              Who uses the account <span className="mono unassigned-user">{acc.user}</span> on {acc.deviceName}?
            </p>
            <p className="caption">Until you answer, this account is not monitored or limited.</p>
            <div className="unassigned-choices">
              {data.profiles.map((c) => (
                <button key={c.profile.id} type="button" className="choice" onClick={() => void assign(acc, { profileId: c.profile.id, label: c.profile.name })}>
                  <Avatar name={c.profile.name} color={c.profile.color} size={24} />
                  {c.profile.name}
                </button>
              ))}
              <button type="button" className="choice" onClick={() => void assign(acc, { parent: true })}>
                A parent
              </button>
              <button type="button" className="choice choice-new" onClick={() => setCreatingFor(acc)}>
                <UserPlus size={18} aria-hidden /> New child
              </button>
            </div>
          </div>
        ))}
      </div>
      <NewChildSheet
        open={creatingFor !== null}
        onClose={() => setCreatingFor(null)}
        onCreated={async (profile) => {
          if (creatingFor) await assign(creatingFor, { profileId: profile.id, label: profile.name });
        }}
      />
    </section>
  );
}
