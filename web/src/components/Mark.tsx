export function Mark({
  size = 24,
  className,
}: {
  size?: number;
  className?: string;
}) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 512 512"
      className={className}
      aria-label="Hangar"
      role="img"
    >
      <rect
        width="512"
        height="512"
        rx="112"
        fill="#10141b"
        stroke="#2a3444"
        strokeWidth="8"
      />
      <g transform="translate(56.3 56.3) scale(0.78)">
        <path
          d="M56 200 256 64 456 200V448H392V224H120V448H56Z"
          fill="#dbe2ec"
        />
        <path d="M136 240H376V288H136Z" fill="#8b96a5" />
        <path d="M136 304H376V352H136Z" fill="#8b96a5" />
        <path d="M136 368H376V432H136Z" fill="var(--color-accent)" />
      </g>
    </svg>
  );
}
