import { lazy, Suspense } from "react";

const LiveView = lazy(() => import("./LiveView"));

interface Props {
  open: boolean;
  deviceId: string;
  deviceName: string;
  childName?: string;
  onClose: () => void;
}

/** Loads the live view code only when the sheet is first opened. */
export function LiveViewLazy(props: Props) {
  if (!props.open) return null;
  return (
    <Suspense fallback={null}>
      <LiveView {...props} />
    </Suspense>
  );
}
