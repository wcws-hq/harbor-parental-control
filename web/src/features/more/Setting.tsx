import type { ReactNode } from "react";
import "./more.css";

interface SettingProps {
  title: string;
  description?: ReactNode;
  /** Compact control shown at the right of the title, such as a Switch. */
  control?: ReactNode;
  /** Wider control shown below the text, such as a Select or Stepper. */
  children?: ReactNode;
}

export function Setting({ title, description, control, children }: SettingProps) {
  return (
    <div className="more-setting">
      <div className="more-setting-head">
        <div className="more-setting-text">
          <h3 className="more-setting-title">{title}</h3>
          {description && <p className="more-setting-desc">{description}</p>}
        </div>
        {control}
      </div>
      {children && <div className="more-setting-body">{children}</div>}
    </div>
  );
}
