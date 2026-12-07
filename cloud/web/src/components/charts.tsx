// Eenvoudige, toegankelijke grafieken in SVG zonder extra bibliotheek. Elke grafiek heeft een
// tabelweergave, een titel en een uitleesregel bij aanwijzen of focus (ook met het toetsenbord).
import { useId, useState, type ReactNode } from "react";
import { formatNumber } from "../lib/format";

export interface Datum {
  key: string;
  label: string;
  value: number;
  /** Optioneel: waarde in de vergelijkingsperiode. */
  previous?: number;
  /** Extra uitleg in de tabel (bijvoorbeeld een uitsplitsing). */
  detail?: string;
}

interface ChartFrameProps {
  title: string;
  description?: string;
  data: Datum[];
  unit: string;
  showPrevious?: boolean;
  children: (props: { onHover: (d: Datum | null) => void }) => ReactNode;
  empty?: string;
}

function ChartFrame({ title, description, data, unit, showPrevious, children, empty = "Geen gegevens in deze periode." }: ChartFrameProps) {
  const [asTable, setAsTable] = useState(false);
  const [hover, setHover] = useState<Datum | null>(null);
  const headingId = useId();
  const total = data.reduce((a, d) => a + d.value, 0);
  const hasData = data.length > 0 && (total > 0 || data.some((d) => (d.previous ?? 0) > 0));

  return (
    <figure className="chart card" aria-labelledby={headingId}>
      <div className="card-header">
        <h3 id={headingId}>{title}</h3>
        {hasData && (
          <button type="button" className="link-button" onClick={() => setAsTable(!asTable)} aria-pressed={asTable}>
            {asTable ? "Als grafiek" : "Als tabel"}
          </button>
        )}
      </div>
      {description && <p className="muted small">{description}</p>}
      {!hasData ? (
        <p className="muted">{empty}</p>
      ) : asTable ? (
        <div className="table-wrap">
          <table>
            <thead>
              <tr>
                <th scope="col">Onderdeel</th>
                <th scope="col" className="num">
                  {showPrevious ? "Deze periode" : unit}
                </th>
                {showPrevious && (
                  <th scope="col" className="num">
                    Vorige periode
                  </th>
                )}
                {data.some((d) => d.detail) && <th scope="col">Uitsplitsing</th>}
              </tr>
            </thead>
            <tbody>
              {data.map((d) => (
                <tr key={d.key}>
                  <th scope="row">{d.label}</th>
                  <td className="num">{formatNumber(d.value)}</td>
                  {showPrevious && <td className="num">{formatNumber(d.previous ?? 0)}</td>}
                  {data.some((x) => x.detail) && <td>{d.detail ?? ""}</td>}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        <>
          {children({ onHover: setHover })}
          <p className="chart-readout" aria-live="polite">
            {hover
              ? `${hover.label}: ${formatNumber(hover.value)} ${unit}${showPrevious ? ` (vorige periode ${formatNumber(hover.previous ?? 0)})` : ""}${hover.detail ? ` · ${hover.detail}` : ""}`
              : "Wijs een balk aan of gebruik Tab voor de precieze waarde."}
          </p>
          {showPrevious && (
            <p className="legend">
              <span className="swatch swatch-1" aria-hidden="true" /> Deze periode <span className="swatch swatch-2" aria-hidden="true" /> Vorige periode
            </p>
          )}
        </>
      )}
    </figure>
  );
}

interface ColumnChartProps {
  title: string;
  description?: string;
  data: Datum[];
  unit: string;
  /** Toon alleen elk n-de label op de x-as (bij veel kolommen). */
  labelEvery?: number;
  showPrevious?: boolean;
}

/** Verticale kolommen, bijvoorbeeld per uur van de dag of per dag. */
export function ColumnChart({ title, description, data, unit, labelEvery = 1, showPrevious = false }: ColumnChartProps) {
  const width = 640;
  const height = 200;
  const pad = { top: 12, right: 8, bottom: 28, left: 32 };
  const max = Math.max(1, ...data.map((d) => Math.max(d.value, showPrevious ? (d.previous ?? 0) : 0)));
  const ticks = niceTicks(max);
  const top = ticks[ticks.length - 1]!;
  const band = (width - pad.left - pad.right) / Math.max(1, data.length);
  const inner = height - pad.top - pad.bottom;
  const y = (v: number) => pad.top + inner - (v / top) * inner;
  const barWidth = Math.max(2, (showPrevious ? band / 2 : band) - 2);

  return (
    <ChartFrame {...{ title, data, unit, showPrevious }} {...(description ? { description } : {})}>
      {({ onHover }) => (
        <svg viewBox={`0 0 ${width} ${height}`} className="chart-svg" role="img" aria-label={`${title}. Gebruik ‘Als tabel’ voor alle waarden.`}>
          {ticks.map((t) => (
            <g key={t}>
              <line x1={pad.left} x2={width - pad.right} y1={y(t)} y2={y(t)} className="grid" />
              <text x={pad.left - 6} y={y(t) + 4} textAnchor="end" className="axis">
                {t}
              </text>
            </g>
          ))}
          {data.map((d, i) => {
            const x = pad.left + i * band + 1;
            return (
              <g
                key={d.key}
                tabIndex={0}
                className="bar-group"
                onMouseEnter={() => onHover(d)}
                onMouseLeave={() => onHover(null)}
                onFocus={() => onHover(d)}
                onBlur={() => onHover(null)}
                aria-label={`${d.label}: ${d.value} ${unit}`}
              >
                <title>{`${d.label}: ${d.value} ${unit}`}</title>
                <rect x={x} y={pad.top} width={band - 2} height={inner} className="hit" />
                {showPrevious && <Bar x={x + barWidth + 1} y={y(d.previous ?? 0)} width={barWidth} base={y(0)} className="bar bar-2" />}
                <Bar x={x} y={y(d.value)} width={barWidth} base={y(0)} className="bar bar-1" />
                {i % labelEvery === 0 && (
                  <text x={x + (band - 2) / 2} y={height - 8} textAnchor="middle" className="axis">
                    {d.label}
                  </text>
                )}
              </g>
            );
          })}
          <line x1={pad.left} x2={width - pad.right} y1={y(0)} y2={y(0)} className="baseline" />
        </svg>
      )}
    </ChartFrame>
  );
}

/** Balk met afgeronde bovenkant op de nullijn. */
function Bar({ x, y, width, base, className }: { x: number; y: number; width: number; base: number; className: string }) {
  const h = Math.max(0, base - y);
  if (h <= 0) return null;
  const r = Math.min(4, width / 2, h);
  return (
    <path
      className={className}
      d={`M${x},${base} V${y + r} Q${x},${y} ${x + r},${y} H${x + width - r} Q${x + width},${y} ${x + width},${y + r} V${base} Z`}
    />
  );
}

/** Horizontale balken met labels, gesorteerd van groot naar klein. */
export function BarList({ title, description, data, unit, showPrevious = false, empty }: { title: string; description?: string; data: Datum[]; unit: string; showPrevious?: boolean; empty?: string }) {
  const max = Math.max(1, ...data.map((d) => Math.max(d.value, showPrevious ? (d.previous ?? 0) : 0)));
  return (
    <ChartFrame {...{ title, data, unit, showPrevious }} {...(description ? { description } : {})} {...(empty ? { empty } : {})}>
      {({ onHover }) => (
        <ul className="bar-list">
          {data.map((d) => (
            <li
              key={d.key}
              tabIndex={0}
              onMouseEnter={() => onHover(d)}
              onMouseLeave={() => onHover(null)}
              onFocus={() => onHover(d)}
              onBlur={() => onHover(null)}
            >
              <span className="bar-label">{d.label}</span>
              <span className="bar-track" aria-hidden="true">
                <span className="bar-fill bar-1" style={{ width: `${(d.value / max) * 100}%` }} />
                {showPrevious && <span className="bar-fill bar-2" style={{ width: `${((d.previous ?? 0) / max) * 100}%` }} />}
              </span>
              <span className="bar-value">
                {formatNumber(d.value)}
                {showPrevious && <span className="muted"> / {formatNumber(d.previous ?? 0)}</span>}
              </span>
            </li>
          ))}
        </ul>
      )}
    </ChartFrame>
  );
}

/** Ronde as-waarden: 0 tot iets boven het maximum, hooguit 5 lijnen. */
export function niceTicks(max: number): number[] {
  const rough = max / 4;
  const pow = 10 ** Math.floor(Math.log10(Math.max(1, rough)));
  const step = [1, 2, 5, 10].map((m) => m * pow).find((s) => s >= rough) ?? pow * 10;
  const ticks: number[] = [];
  for (let v = 0; v < max + step; v += step) ticks.push(v);
  return ticks;
}

/** Statistiektegel met vergelijking met de vorige periode. */
export function StatTile({ label, value, previous, format = (v) => formatNumber(v), higherIsConcern = false }: {
  label: string;
  value: number | null | undefined;
  previous?: number | null | undefined;
  format?: (v: number) => string;
  /** Meer is een aandachtspunt (bijvoorbeeld spoed); alleen voor de toon van de tekst. */
  higherIsConcern?: boolean;
}) {
  let delta: string | null = null;
  let tone = "";
  if (value != null && previous != null) {
    if (previous === 0) delta = value === 0 ? "gelijk aan vorige periode" : "nieuw t.o.v. vorige periode";
    else {
      const pct = Math.round(((value - previous) / previous) * 100);
      delta = pct === 0 ? "gelijk aan vorige periode" : `${pct > 0 ? "+" : ""}${pct}% t.o.v. vorige periode`;
      if (pct !== 0) tone = (pct > 0) === higherIsConcern ? "delta-concern" : "delta-neutral";
    }
  }
  return (
    <div className="stat">
      <span className="stat-label">{label}</span>
      <span className="stat-value">{value == null ? "—" : format(value)}</span>
      {delta && <span className={`stat-delta ${tone}`}>{delta}</span>}
    </div>
  );
}
