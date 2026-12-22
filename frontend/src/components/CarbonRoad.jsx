import React, { useEffect, useMemo, useRef, useState } from 'react';
import { formatCarbon, formatShare } from '../lib/footprint';
import { CAR_KG_PER_KM, ROAD_HEIGHT, WIDTH, formatDrive, layoutRoad } from '../lib/carbonRoad';
import './CarbonRoad.css';

const KINDS = { storage: 'Storage', compute: 'Compute in use', idle: 'GPU idle', other: 'Other', estimate: 'Nodes' };
const MOVE_MS = 900;

const reducedMotion = () => Boolean(window.matchMedia?.('(prefers-reduced-motion: reduce)').matches);
const ease = (t) => (t < 0.5 ? 4 * t ** 3 : 1 - (2 - 2 * t) ** 3 / 2);

// useProgress moves from 0 to 1 when `on` turns true, and back.
function useProgress(on) {
  const [progress, setProgress] = useState(on ? 1 : 0);
  const now = useRef(progress);
  useEffect(() => {
    const target = on ? 1 : 0;
    const set = (v) => {
      now.current = v;
      setProgress(v);
    };
    if (now.current === target) return undefined;
    if (reducedMotion()) {
      set(target);
      return undefined;
    }
    let last = null;
    let frame = window.requestAnimationFrame(function tick(time) {
      const step = last === null ? 0 : (time - last) / MOVE_MS;
      last = time;
      set(on ? Math.min(1, now.current + step) : Math.max(0, now.current - step));
      if (now.current !== target) frame = window.requestAnimationFrame(tick);
    });
    return () => window.cancelAnimationFrame(frame);
  }, [on]);
  return progress;
}

function pathBetween(from, to, t) {
  return `M${from.map(([x, y], i) => `${(x + (to[i][0] - x) * t).toFixed(1)} ${(y + (to[i][1] - y) * t).toFixed(1)}`).join('L')}`;
}

function Car({ x, y }) {
  return (
    <g transform={`translate(${x} ${y})`}>
      <path d="M-13 5v-5q0-3 4-3.500l4-5h9l5 5q4 .5 4 3.500v5z" className="fill-foreground" />
      {[-7, 7].map((cx) => (
        <circle key={cx} cx={cx} cy="5.500" r="3" className="fill-card stroke-foreground" strokeWidth="1.500" />
      ))}
    </g>
  );
}

const tab = (on) => `rounded-md px-2 py-1 text-xs ${on ? 'bg-secondary text-secondary-foreground' : 'text-muted-foreground hover:text-foreground'}`;

// CarbonRoad shows a footprint as a drive in a diesel car. "One trip" is a
// winding road where each part is a stretch; "Side by side" moves every
// stretch to a lane of its own, all from the same start, to compare them.
//
// parts: [{ key, label, short, kgCO2e, kind, zoom }]; `kind` is the colour
// (KINDS), `short` a name for the road when `label` does not fit.
// Parts with `zoom` can be opened as a trip of their own, named `zoomLabel`.
// `approx` marks every figure as an estimate.
export default function CarbonRoad({ parts, zoomLabel = '', approx = false }) {
  const [compare, setCompare] = useState(false);
  const [zoomed, setZoomed] = useState(false);
  const [active, setActive] = useState(null);
  const progress = useProgress(compare);
  const inside = useMemo(() => parts.filter((p) => p.zoom && p.kgCO2e > 0), [parts]);
  const canZoom = inside.length > 0 && inside.length < parts.filter((p) => p.kgCO2e > 0).length;
  const isZoomed = zoomed && canZoom;
  const layout = useMemo(() => layoutRoad(isZoomed ? inside : parts), [isZoomed, inside, parts]);
  if (!layout) return null;

  const about = approx ? '≈ ' : '';
  const zoomTo = (value) => {
    setZoomed(value);
    setActive(null);
  };
  const shown = layout.stretches.find((s) => s.key === active);
  const kg = shown ? shown.kgCO2e : layout.total;
  const kinds = [...new Set(layout.stretches.map((s) => s.kind))];
  const t = ease(progress);
  const roadOpacity = Math.max(0, 1 - 3 * progress);
  const laneOpacity = Math.max(0, 3 * progress - 2);
  const height = Math.max(ROAD_HEIGHT, layout.lanesHeight + 22);

  return (
    <div className="carbon-road">
      <div className="mb-3 flex flex-wrap items-start justify-between gap-2">
        <div>
          <p className="text-sm font-medium">
            {shown ? shown.label : isZoomed ? zoomLabel : 'The whole trip'}: {about}{formatCarbon(kg)} CO₂e
          </p>
          <p className="text-xs text-muted-foreground">
            Like driving a diesel car {formatDrive(kg)}{shown ? `, ${formatShare(shown.share)} of ${isZoomed ? 'this part' : 'the trip'}` : ''}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-1">
          {canZoom && (
            <button type="button" className={`${tab(false)} border`} onClick={() => zoomTo(!isZoomed)}>
              {isZoomed ? '← Whole trip' : `Zoom into ${zoomLabel}`}
            </button>
          )}
          <div className="flex items-center gap-1" role="group" aria-label="How to show the trip">
            <button type="button" aria-pressed={!compare} className={tab(!compare)} onClick={() => setCompare(false)}>One trip</button>
            <button type="button" aria-pressed={compare} className={tab(compare)} onClick={() => setCompare(true)}>Side by side</button>
          </div>
        </div>
      </div>

      <div className="overflow-x-auto">
        <svg viewBox={`0 0 ${WIDTH} ${height}`} className="mx-auto w-full min-w-[560px] max-w-[760px]" role="group" aria-label={`${about}${formatCarbon(layout.total)} of CO₂ equivalent as a drive of ${formatDrive(layout.total)}`} fontSize="12">
          {laneOpacity > 0 && (
            <g opacity={laneOpacity} aria-hidden="true">
              {layout.laneTicks.map((k) => (
                <g key={k.label}>
                  <line x1={k.x} x2={k.x} y1="0" y2={layout.lanesHeight} className="stroke-border" />
                  <text x={k.x} y={layout.lanesHeight + 15} textAnchor="middle" className="fill-muted-foreground">{k.label}</text>
                </g>
              ))}
            </g>
          )}
          {layout.stretches.map((s) => {
            const zoomable = canZoom && !isZoomed && s.zoom;
            const d = pathBetween(s.road, s.lane, t);
            return (
              <g
                key={s.key}
                className="carbon-stretch"
                role={zoomable ? 'button' : 'img'}
                tabIndex={0}
                aria-label={`${s.label}: ${about}${formatCarbon(s.kgCO2e)} CO₂e, ${formatDrive(s.kgCO2e)} by car, ${formatShare(s.share)}${zoomable ? `. Zoom into ${zoomLabel}` : ''}`}
                style={{ opacity: active && active !== s.key ? 0.25 : 1 }}
                onMouseEnter={() => setActive(s.key)}
                onMouseLeave={() => setActive(null)}
                onFocus={() => setActive(s.key)}
                onBlur={() => setActive(null)}
                onClick={() => (zoomable ? zoomTo(true) : setActive(s.key))}
                onKeyDown={(e) => {
                  if (zoomable && (e.key === 'Enter' || e.key === ' ')) {
                    e.preventDefault();
                    zoomTo(true);
                  }
                }}
              >
                {progress === 1 && <rect x="0" y={s.laneY - 16} width={WIDTH} height="32" fill="transparent" />}
                <path d={d} fill="none" stroke={`var(--road-${s.kind})`} strokeWidth={30 - 12 * t} />
                <path d={d} fill="none" stroke="#fff" strokeOpacity="0.75" strokeWidth={2 - 0.5 * t} strokeDasharray="9 9" />
                {roadOpacity > 0 && s.roadLabel && (
                  <g opacity={roadOpacity} textAnchor="middle">
                    <text x={s.roadLabel.x} y={s.roadLabel.y + 31} fontWeight="600" className="fill-foreground">{s.roadLabel.text}</text>
                    <text x={s.roadLabel.x} y={s.roadLabel.y + 46} className="fill-muted-foreground">{formatDrive(s.kgCO2e)}</text>
                  </g>
                )}
                {laneOpacity > 0 && (
                  <g opacity={laneOpacity}>
                    <text x={layout.laneStart - 10} y={s.laneY + 4} textAnchor="end" fontWeight="600" className="fill-foreground">{s.laneLabel}</text>
                    <Car x={s.laneEnd + 20} y={s.laneY} />
                    <text x={s.laneEnd + 40} y={s.laneY + 4} className="fill-foreground">
                      {formatDrive(s.kgCO2e)}
                      <tspan className="fill-muted-foreground"> · {about}{formatCarbon(s.kgCO2e)}</tspan>
                    </text>
                  </g>
                )}
              </g>
            );
          })}
          {roadOpacity > 0 && (
            <g opacity={roadOpacity} className="pointer-events-none fill-muted-foreground" aria-hidden="true">
              <text x="20" y="14">0 km</text>
              {layout.roadTicks.map((k) => (
                <g key={k.label}>
                  <path d={`M${k.x} ${k.y - 21}v5`} className="stroke-muted-foreground" strokeWidth="1.500" />
                  <text x={k.x} y={k.y - 26} textAnchor="middle">{k.label}</text>
                </g>
              ))}
              <text x="690" y="216" textAnchor="end" fontWeight="600" className="fill-foreground">{formatDrive(layout.total)}</text>
            </g>
          )}
        </svg>
      </div>

      <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
        {kinds.length > 1 && kinds.map((k) => (
          <span key={k}>
            <span className="mr-1.5 inline-block h-2.5 w-2.5 rounded-sm align-middle" style={{ backgroundColor: `var(--road-${k})` }} />
            {KINDS[k]}
          </span>
        ))}
        <span>
          Each stretch is as long as the drive that emits as much. Fuel only, {CAR_KG_PER_KM * 1000} g per km (
          <a className="underline" href="https://impactco2.fr" target="_blank" rel="noreferrer">ADEME, Impact CO2</a>).
        </span>
      </div>
    </div>
  );
}
