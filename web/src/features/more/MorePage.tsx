import { useState } from "react";
import type { CSSProperties } from "react";
import { Bell, ChartBar, CircleHalf, Desktop, EnvelopeSimple, GearSix, Lock, SignOut, Users } from "@phosphor-icons/react";
import { api } from "../../api/client";
import type { SessionInfo } from "../../api/types";
import { Group, PageHeader, Row } from "../../ui/Layout";
import { ConfirmSheet } from "../../ui/Sheet";
import { useDevices } from "../../lib/data";
import { peekCache } from "../../lib/store";
import { dropSession } from "../../lib/session";
import { errorText, toast } from "../../lib/toast";
import { Appearance } from "./Appearance";
import { Computers } from "./Computers";
import { Notifications } from "./Notifications";
import { Parents } from "./Parents";
import { Password } from "./Password";
import { ReportEmail } from "./ReportEmail";
import { Security } from "./Security";
import { SettingsScreen } from "./SettingsScreen";
import "./more.css";

function MoreIndex() {
  const devices = useDevices();
  const [confirming, setConfirming] = useState(false);
  const user = peekCache<SessionInfo>("session")?.user;
  const online = devices.data?.filter((d) => d.online).length ?? 0;

  const signOut = async () => {
    try {
      await api.logout();
    } catch (err) {
      toast.error(errorText(err));
      return;
    }
    dropSession();
  };

  const stagger = (i: number): CSSProperties => ({ "--i": i }) as CSSProperties;

  return (
    <div className="more-screen">
      <PageHeader title="More" subtitle={user ? `${user.name}, ${user.email}` : undefined} />
      <div className="section-stack">
        <div className="enter" style={stagger(0)}>
          <Group>
            <Row to="/reports" icon={<ChartBar size={22} />} title="Reports" detail="Weekly summaries and history" />
            <Row
              to="/more/computers"
              icon={<Desktop size={22} />}
              title="Computers"
              detail="Paired computers and their accounts"
              trailing={devices.data ? <span className="mono">{devices.data.length > 0 ? `${devices.data.length}, ${online} online` : "None"}</span> : undefined}
            />
            <Row to="/more/parents" icon={<Users size={22} />} title="Parents" detail="Who can sign in" />
          </Group>
        </div>
        <div className="enter" style={stagger(1)}>
          <Group>
            <Row to="/more/notifications" icon={<Bell size={22} />} title="Notifications" detail="Push alerts on this device" />
            <Row to="/more/report-email" icon={<EnvelopeSimple size={22} />} title="Report email" detail="Weekly email to parents" />
          </Group>
        </div>
        <div className="enter" style={stagger(2)}>
          <Group>
            <Row to="/more/settings" icon={<GearSix size={22} />} title="Settings" detail="Time zone, HTTPS inspection, history" />
            <Row to="/more/appearance" icon={<CircleHalf size={22} />} title="Appearance" detail="System, light or dark" />
            <Row to="/more/security" icon={<Lock size={22} />} title="Security" detail="Passkeys, password and signed-in devices" />
          </Group>
        </div>
        <div className="enter" style={stagger(3)}>
          <Group>
            <Row danger icon={<SignOut size={22} />} title="Sign out" onClick={() => setConfirming(true)} />
          </Group>
        </div>
      </div>

      <ConfirmSheet
        open={confirming}
        onClose={() => setConfirming(false)}
        title="Sign out?"
        confirmLabel="Sign out"
        danger
        body="You will need to sign in again to see your children's activity on this device."
        onConfirm={signOut}
      />
    </div>
  );
}

export function MorePage({ section }: { section: string | undefined }) {
  switch (section) {
    case "computers":
      return <Computers />;
    case "parents":
      return <Parents />;
    case "notifications":
      return <Notifications />;
    case "report-email":
      return <ReportEmail />;
    case "settings":
      return <SettingsScreen />;
    case "appearance":
      return <Appearance />;
    case "security":
      return <Security />;
    case "password":
      return <Password />;
    default:
      return <MoreIndex />;
  }
}
