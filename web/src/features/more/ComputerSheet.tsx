import { useId, useState } from "react";
import { api } from "../../api/client";
import type { DeviceAccount, DeviceLive, Health, Overview, Profile } from "../../api/types";
import { Button } from "../../ui/Button";
import { TextField } from "../../ui/Controls";
import { Banner } from "../../ui/Layout";
import { ConfirmSheet, Sheet } from "../../ui/Sheet";
import { useProfiles } from "../../lib/data";
import { dateShort, osLabel } from "../../lib/fmt";
import { invalidate, optimistic, setCache } from "../../lib/store";
import { errorText, toast } from "../../lib/toast";
import { Warning } from "@phosphor-icons/react";
import { healthIssues, OnlineStatus } from "./DeviceStatus";
import { Select } from "./Select";
import "./more.css";

const PARENT = "parent";
const UNSET = "unset";

function accountValue(account: DeviceAccount): string {
  if (account.profileId) return account.profileId;
  return account.parent ? PARENT : UNSET;
}

/** What the device list shows after a parent chose: the account is theirs now, no longer mapped by the rule. */
function withAccount(device: DeviceLive, user: string, profileId: string | null): DeviceLive {
  return { ...device, accounts: device.accounts.map((a) => (a.user === user ? { ...a, profileId, parent: profileId === null, auto: false } : a)) };
}

function AccountRow({ device, account, profiles }: { device: DeviceLive; account: DeviceAccount; profiles: Profile[] }) {
  const id = useId();
  const value = accountValue(account);
  const known = profiles.some((p) => p.id === value);
  const options = [
    ...(value === UNSET ? [{ value: UNSET, label: "Not set", disabled: true }] : []),
    ...(value !== UNSET && value !== PARENT && !known ? [{ value, label: "Unknown child" }] : []),
    ...profiles.map((p) => ({ value: p.id, label: p.name })),
    { value: PARENT, label: "Parent (not monitored)" },
  ];

  const assign = async (next: string) => {
    const profileId = next === PARENT ? null : next;
    try {
      const saved = await optimistic<Overview, DeviceLive>(
        "overview",
        (o) => ({
          ...o,
          unassigned: o.unassigned.filter((u) => !(u.deviceId === device.id && u.user === account.user)),
          devices: o.devices.map((d) => (d.id === device.id ? withAccount(d, account.user, profileId) : d)),
        }),
        () =>
          optimistic<DeviceLive[], DeviceLive>(
            "devices",
            (all) => all.map((d) => (d.id === device.id ? withAccount(d, account.user, profileId) : d)),
            () => api.assignAccount(device.id, account.user, profileId === null ? { profileId: null, parent: true } : { profileId }),
          ),
      );
      setCache<DeviceLive[]>("devices", (all) => all?.map((d) => (d.id === saved.id ? saved : d)));
      invalidate("overview");
    } catch (err) {
      toast.error(errorText(err));
    }
  };

  return (
    <div className="field more-account">
      <div className="more-account-head">
        <label className="field-label" htmlFor={id}>
          {account.user}
        </label>
        <span className="more-tag" data-kind={account.admin ? "admin" : "standard"}>
          {account.admin ? "Admin" : "Standard"}
        </span>
        <span className="caption more-account-origin">{account.auto ? "Automatic" : "Set by you"}</span>
      </div>
      <Select id={id} value={value} options={options} onChange={(v) => void assign(v)} />
    </div>
  );
}

function RenameSheet({ device, open, onClose }: { device: DeviceLive; open: boolean; onClose: () => void }) {
  const [name, setName] = useState(device.name);
  const clean = name.trim();
  const valid = clean.length > 0 && clean !== device.name;

  const save = async () => {
    if (!valid) return;
    onClose();
    try {
      const saved = await optimistic<DeviceLive[], DeviceLive>("devices", (all) => all.map((d) => (d.id === device.id ? { ...d, name: clean } : d)), () => api.renameDevice(device.id, clean));
      setCache<DeviceLive[]>("devices", (all) => all?.map((d) => (d.id === saved.id ? saved : d)));
      invalidate("overview");
    } catch (err) {
      toast.error(errorText(err));
    }
  };

  return (
    <Sheet
      open={open}
      onClose={onClose}
      title="Rename computer"
      footer={
        <div className="sheet-actions">
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" form="more-rename" variant="primary" disabled={!valid}>
            Save
          </Button>
        </div>
      }
    >
      <form
        id="more-rename"
        onSubmit={(e) => {
          e.preventDefault();
          void save();
        }}
      >
        <TextField label="Name" value={name} onChange={setName} maxLength={60} autoComplete="off" hint="Shown on this screen and in activity, for example Maya's laptop." />
      </form>
    </Sheet>
  );
}

function protection(h: Health): [string, boolean][] {
  return [
    ["Web proxy", h.proxyOk],
    ["App lookups (DNS)", h.dnsOk],
    ["Certificate", h.caOk],
    ["QUIC block", h.quicBlocked],
  ];
}

interface Props {
  device: DeviceLive;
  open: boolean;
  onClose: () => void;
}

export function ComputerSheet({ device, open, onClose }: Props) {
  const profiles = useProfiles();
  const [renaming, setRenaming] = useState(false);
  const [renameKey, setRenameKey] = useState(0);
  const [removing, setRemoving] = useState(false);
  const issues = healthIssues(device);

  const remove = async () => {
    try {
      await api.deleteDevice(device.id);
    } catch (err) {
      toast.error(errorText(err));
      return;
    }
    setCache<DeviceLive[]>("devices", (all) => all?.filter((d) => d.id !== device.id));
    invalidate("overview");
    setRemoving(false);
    onClose();
    toast.show(`${device.name} removed`);
  };

  return (
    <>
      <Sheet
        open={open}
        onClose={onClose}
        title={device.name}
        footer={
          <div className="sheet-actions more-actions">
            <Button variant="danger" onClick={() => setRemoving(true)}>
              Remove
            </Button>
            <Button
              onClick={() => {
                setRenameKey((k) => k + 1);
                setRenaming(true);
              }}
            >
              Rename
            </Button>
          </div>
        }
      >
        <div className="more-kvs">
          <div className="more-kv">
            <span className="more-kv-label">Status</span>
            <span className="more-kv-value">
              <OnlineStatus device={device} />
            </span>
          </div>
          <div className="more-kv">
            <span className="more-kv-label">System</span>
            <span className="more-kv-value">{osLabel(device.os)}</span>
          </div>
          <div className="more-kv">
            <span className="more-kv-label">Computer name</span>
            <span className="more-kv-value mono">{device.hostname}</span>
          </div>
          <div className="more-kv">
            <span className="more-kv-label">Agent version</span>
            <span className="more-kv-value mono">{device.agentVersion}</span>
          </div>
          <div className="more-kv">
            <span className="more-kv-label">Added</span>
            <span className="more-kv-value">{dateShort(device.pairedAt)}</span>
          </div>
        </div>

        {issues.length > 0 ? (
          <Banner tone="warn" icon={<Warning size={20} />} title="Needs attention">
            <ul className="more-issues">
              {issues.map((issue) => (
                <li key={issue}>{issue}</li>
              ))}
            </ul>
          </Banner>
        ) : (
          device.online && <p className="caption">The agent reports no problems.</p>
        )}

        {device.online && device.state && (
          <section className="more-protection" aria-label="Protection">
            <h3 className="group-title">Protection</h3>
            <div className="more-kvs">
              {protection(device.state.health).map(([label, ok]) => (
                <div key={label} className="more-kv more-check" data-ok={ok}>
                  <span className="more-kv-label">{label}</span>
                  <span className="more-kv-value">{ok ? "OK" : "Needs attention"}</span>
                </div>
              ))}
            </div>
          </section>
        )}

        <section className="more-accounts" aria-label="Accounts on this computer">
          <h3 className="group-title">Accounts</h3>
          {device.accounts.length === 0 ? (
            <p className="caption">No accounts yet. They appear here once the agent has reported this computer's accounts.</p>
          ) : (
            <>
              {device.accounts.map((account) => (
                <AccountRow key={account.user} device={device} account={account} profiles={profiles.data ?? []} />
              ))}
              <p className="caption">Standard accounts are monitored automatically. Administrator accounts are treated as parents. Change an account here to override that.</p>
            </>
          )}
        </section>
      </Sheet>

      <RenameSheet key={renameKey} device={device} open={renaming} onClose={() => setRenaming(false)} />
      <ConfirmSheet
        open={removing}
        onClose={() => setRemoving(false)}
        title={`Remove ${device.name}?`}
        confirmLabel="Remove computer"
        danger
        body="Harbor revokes this computer's access and tells the agent to stop and unpair. The computer is no longer monitored or restricted. To use it again, add it with a new code."
        onConfirm={remove}
      />
    </>
  );
}
