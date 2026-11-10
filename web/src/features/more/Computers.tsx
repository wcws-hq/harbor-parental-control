import { useState } from "react";
import type { CSSProperties } from "react";
import { CaretRight, Desktop, Plus, WarningCircle } from "@phosphor-icons/react";
import type { DeviceLive } from "../../api/types";
import { Button } from "../../ui/Button";
import { Banner, EmptyState, ErrorState, Group, PageHeader, SkeletonRows } from "../../ui/Layout";
import { useDevices, useOverview } from "../../lib/data";
import { osLabel, plural } from "../../lib/fmt";
import { AddComputer } from "./AddComputer";
import { ComputerSheet } from "./ComputerSheet";
import { HealthSummary, OnlineStatus } from "./DeviceStatus";
import "./more.css";

function DeviceRow({ device, undecided, index, onOpen }: { device: DeviceLive; undecided: number; index: number; onOpen: () => void }) {
  return (
    <button type="button" className="more-device row row-action enter" style={{ "--i": index } as CSSProperties} onClick={onOpen}>
      <span className="row-icon">
        <Desktop size={22} />
      </span>
      <span className="row-main">
        <span className="row-title">{device.name}</span>
        <span className="row-detail">
          {osLabel(device.os)} · Agent <span className="mono">{device.agentVersion}</span>
        </span>
        <span className="row-detail more-device-status">
          <OnlineStatus device={device} />
          <HealthSummary device={device} />
        </span>
        {undecided > 0 && <span className="row-detail more-health-warn">{plural(undecided, "account")} not set</span>}
      </span>
      <CaretRight size={16} className="row-chevron" aria-hidden />
    </button>
  );
}

export function Computers() {
  const devices = useDevices();
  const overview = useOverview();
  const [adding, setAdding] = useState(false);
  const [selected, setSelected] = useState<DeviceLive | null>(null);
  const [sheetOpen, setSheetOpen] = useState(false);

  const list = devices.data;
  // With no child there is nothing to choose between; adding the first child maps standard accounts by itself.
  const undecided = overview.data && overview.data.profiles.length > 0 ? overview.data.unassigned : [];
  const live = selected ? (list?.find((d) => d.id === selected.id) ?? selected) : null;
  const online = list?.filter((d) => d.online).length ?? 0;

  const open = (device: DeviceLive) => {
    setSelected(device);
    setSheetOpen(true);
  };

  return (
    <div className="more-screen">
      <PageHeader
        title="Computers"
        subtitle={list && list.length > 0 ? `${list.length} paired, ${online} online` : undefined}
        backTo="/more"
        actions={
          <Button size="sm" variant="secondary" icon={<Plus size={16} />} onClick={() => setAdding(true)}>
            Add a computer
          </Button>
        }
      />
      <div className="section-stack">
        {devices.loading && <SkeletonRows count={3} />}
        {devices.error && <ErrorState error={devices.error} onRetry={() => void devices.reload()} />}
        {list && list.length === 0 && (
          <EmptyState
            icon={<Desktop size={24} />}
            title="No computers yet"
            body="Install the Harbor agent on a Windows PC or a Mac. It takes a few minutes and you need an administrator account on that computer."
            action={
              <Button variant="primary" icon={<Plus size={18} />} onClick={() => setAdding(true)}>
                Add a computer
              </Button>
            }
          />
        )}
        {undecided.length > 0 && (
          <Banner tone="warn" icon={<WarningCircle size={20} />} title={`${plural(undecided.length, "account")} not set`}>
            Open a computer and choose which child uses each account, or mark it as a parent account.
          </Banner>
        )}
        {list && list.length > 0 && (
          <Group>
            {list.map((device, i) => (
              <DeviceRow key={device.id} device={device} index={i} undecided={undecided.filter((u) => u.deviceId === device.id).length} onOpen={() => open(device)} />
            ))}
          </Group>
        )}
      </div>

      {live && <ComputerSheet device={live} open={sheetOpen} onClose={() => setSheetOpen(false)} />}
      <AddComputer open={adding} onClose={() => setAdding(false)} />
    </div>
  );
}
