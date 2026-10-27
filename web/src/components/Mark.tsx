export function Mark({ size = 24, className }: { size?: number; className?: string }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 32 32"
      className={className}
      aria-label="Hangar"
      role="img"
    >
      <rect width="32" height="32" rx="7" fill="#10141b" stroke="#2a3444" />
      <path d="M9 22.5V13.6L16 9l7 4.6v8.9h-4.7v-5.4h-4.6v5.4Z" fill="var(--color-accent)" />
    </svg>
  );
}
