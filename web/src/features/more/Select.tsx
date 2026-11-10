interface SelectOption {
  value: string;
  label: string;
  disabled?: boolean;
}

interface SelectProps {
  id?: string;
  value: string;
  options: SelectOption[];
  onChange: (value: string) => void;
  /** Accessible name when no visible label points at the control. */
  label?: string;
  describedBy?: string;
  disabled?: boolean;
}

export function Select({ id, value, options, onChange, label, describedBy, disabled }: SelectProps) {
  return (
    <select id={id} className="select" value={value} aria-label={label} aria-describedby={describedBy} disabled={disabled} onChange={(e) => onChange(e.target.value)}>
      {options.map((o) => (
        <option key={o.value} value={o.value} disabled={o.disabled}>
          {o.label}
        </option>
      ))}
    </select>
  );
}
