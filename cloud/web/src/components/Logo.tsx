// Het Slingbag-merk: een schoudertas met klep, een gouden draagband en een hartje op de klep.
// Plat, drie kleuren uit het palet (blauw, goud, wit). Dezelfde tekening als public/icon.svg.
import { useId } from "react";

export function LogoMark({ size = 32 }: { size?: number }) {
  const clip = useId();
  return (
    <svg width={size} height={size} viewBox="0 0 64 64" aria-hidden="true" focusable="false">
      <defs>
        <clipPath id={clip}>
          <rect width="64" height="64" rx="15" />
        </clipPath>
      </defs>
      <rect width="64" height="64" rx="15" fill="#1D5BD8" />
      <g clipPath={`url(#${clip})`}>
        <path d="M21 31L58 -3" fill="none" stroke="#E8B931" strokeWidth="6.5" />
      </g>
      <path
        d="M13 31.5C13 28.5 15.5 26 18.5 26H43.5C46.5 26 49 28.5 49 31.5V46C49 50.4 45.4 54 41 54H21C16.6 54 13 50.4 13 46Z"
        fill="#fff"
      />
      <path d="M14 33Q31 43.5 48 33" fill="none" stroke="#1D5BD8" strokeWidth="2.6" strokeLinecap="round" />
      <path
        d="M31 50.5C26.6 47.4 25.4 45.2 25.4 43.6C25.4 42 26.6 41 27.9 41C29.3 41 30.4 41.8 31 42.9C31.6 41.8 32.7 41 34.1 41C35.4 41 36.6 42 36.6 43.6C36.6 45.2 35.4 47.4 31 50.5Z"
        fill="#1D5BD8"
        transform="translate(0 1.1)"
      />
    </svg>
  );
}

/** Merk plus woordmerk ("slingbag" in Inter, vet). */
export function Logo({ size = 34 }: { size?: number }) {
  return (
    <span className="logo">
      <LogoMark size={size} />
      <span className="brand-name">Slingbag</span>
    </span>
  );
}
