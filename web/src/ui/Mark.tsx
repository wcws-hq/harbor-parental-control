export function Mark({ size = 28 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 512 512" aria-hidden className="mark">
      <rect width="512" height="512" rx="112" fill="var(--accent)" />
      <path d="M150 384 V262 a106 106 0 0 1 212 0 V384" fill="none" stroke="var(--on-accent)" strokeWidth="44" strokeLinecap="round" strokeLinejoin="round" />
      <circle cx="256" cy="314" r="34" fill="var(--on-accent)" />
    </svg>
  );
}
