import React, { useId, useMemo, useState } from 'react';
import { formatCarbon, formatShare } from '../lib/footprint';
import { formatVolume, gasVolume, layoutScene } from '../lib/carbonScene';
import './CarbonScene.css';

const WIDTH = 640;
const HEIGHT = 300;
const LABEL = 11;

// Reference draws the thing the pile is compared with, standing on the
// ground at the bubbles' scale.
function Reference({ kind, x, width, height }) {
  const y = HEIGHT - height;
  if (kind === 'person') {
    // Drawn in a 60 x 170 box: one unit is a centimetre.
    return (
      <g transform={`translate(${x} ${y}) scale(${height / 170})`}>
        <circle cx="30" cy="12" r="12" />
        <path d="M30 27c-12 0-19 6-19 17v42a5 5 0 0 0 10 0V50h1v114a6 6 0 0 0 7 6 6 6 0 0 0 0-1V100h2v69a6 6 0 0 0 0 1 6 6 0 0 0 7-6V50h1v36a5 5 0 0 0 10 0V44c0-11-7-17-19-17Z" />
      </g>
    );
  }
  if (kind === 'building') {
    const cell = height / 10;
    return (
      <g>
        <rect x={x} y={y} width={width} height={height} rx="2" />
        {Array.from({ length: 40 }, (_, i) => (
          <rect key={i} className="fill-card" x={x + ((i % 4) + 0.3) * (width / 4)} y={y + (Math.floor(i / 4) + 0.3) * cell} width={(width / 4) * 0.4} height={cell * 0.45} />
        ))}
      </g>
    );
  }
  return <circle cx={x + width / 2} cy={HEIGHT - height / 2} r={height / 2} />;
}

// CarbonScene shows a footprint as the gas itself: one bubble per part, each
// with the real volume of that much CO2, next to a person (or a football, or
// a building) at the same scale. The list beside it names every bubble and
// carries the exact figures; the two highlight each other.
//
// views: [{ value, label, parts: [{ key, label, kgCO2e, muted }],
// chronological }]. Views without parts are not offered. `approx` marks
// every figure as an estimate.
export default function CarbonScene({ views, color, approx = false }) {
  const offered = views.filter((v) => v.parts.some((p) => p.kgCO2e > 0));
  const [selected, setSelected] = useState(null);
  const [active, setActive] = useState(null);
  const [round, setRound] = useState(0);
  const gradient = `bubble-${useId().replace(/:/g, '')}`;
  const view = offered.find((v) => v.value === selected) || offered[0];
  const parts = view?.parts;
  const chronological = Boolean(view?.chronological);
  const scene = useMemo(() => (parts ? layoutScene(parts, { width: WIDTH, height: HEIGHT, chronological }) : null), [parts, chronological]);
  if (!scene) return null;

  const total = scene.bubbles.reduce((sum, b) => sum + b.kgCO2e, 0);
  const about = approx ? '≈ ' : '';
  const step = Math.min(70, 1600 / scene.bubbles.length); // ms between two bubbles
  const describe = (b) => `${b.label}: ${about}${formatCarbon(b.kgCO2e)} CO₂e, ${formatVolume(gasVolume(b.kgCO2e))} of gas`;
  const choose = (value) => {
    setSelected(value);
    setActive(null);
    setRound((n) => n + 1);
  };
  const shown = scene.bubbles.find((b) => b.key === active);

  return (
    <div>
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <p className="text-sm font-medium">
          {shown ? describe(shown) : `${about}${formatVolume(gasVolume(total))} of CO₂, at its real size`}
        </p>
        <div className="flex items-center gap-1" role="group" aria-label="What each bubble is">
          {offered.map((v) => (
            <button
              key={v.value}
              type="button"
              aria-pressed={v.value === view.value}
              onClick={() => choose(v.value)}
              className={`rounded-md px-2 py-1 text-xs ${v.value === view.value ? 'bg-secondary text-secondary-foreground' : 'text-muted-foreground hover:text-foreground'}`}
            >
              {v.label}
            </button>
          ))}
          {chronological && (
            <button type="button" onClick={() => setRound((n) => n + 1)} className="rounded-md px-2 py-1 text-xs text-muted-foreground hover:text-foreground">
              ↻ Replay
            </button>
          )}
        </div>
      </div>

      <div className="grid gap-6 md:grid-cols-[3fr_2fr]">
        <figure>
          <svg
            viewBox={`0 0 ${WIDTH} ${HEIGHT + 22}`}
            className="w-full"
            role="img"
            aria-label={`${about}${formatCarbon(total)} of CO₂ equivalent drawn as ${scene.bubbles.length} bubbles of gas at real size, next to a ${scene.reference.label}`}
            onMouseLeave={() => setActive(null)}
          >
            <defs>
              <radialGradient id={gradient} cx="35%" cy="30%" r="75%">
                <stop offset="0%" stopColor={color} stopOpacity="0.35" />
                <stop offset="70%" stopColor={color} stopOpacity="0.7" />
                <stop offset="100%" stopColor={color} stopOpacity="1" />
              </radialGradient>
            </defs>
            <line x1="0" x2={WIDTH} y1={HEIGHT + 0.5} y2={HEIGHT + 0.5} className="stroke-border" />
            <g className="fill-muted-foreground">
              <Reference {...scene.reference} />
              <text x={Math.max(scene.reference.x + scene.reference.width / 2, 44)} y={HEIGHT + 16} fontSize={LABEL} textAnchor="middle">
                {scene.reference.label}
              </text>
            </g>
            <g key={`${view.value}/${round}`}>
              {scene.bubbles.map((b, i) => (
                <g
                  key={b.key}
                  className="carbon-bubble"
                  style={{ animationDelay: `${i * step}ms` }}
                  onMouseEnter={() => setActive(b.key)}
                >
                  <g style={{ opacity: active && active !== b.key ? 0.3 : 1, transition: 'opacity 150ms' }}>
                    <circle cx={b.cx} cy={b.cy} r={Math.max(b.r - 1, 0.5)} fill={b.muted ? '#94a3b8' : `url(#${gradient})`} fillOpacity={b.muted ? 0.45 : 1} />
                    <ellipse
                      cx={b.cx - b.r * 0.35}
                      cy={b.cy - b.r * 0.45}
                      rx={b.r * 0.2}
                      ry={b.r * 0.11}
                      transform={`rotate(-35 ${b.cx - b.r * 0.35} ${b.cy - b.r * 0.45})`}
                      fill="#fff"
                      fillOpacity="0.45"
                    />
                    {b.label.length * LABEL * 0.6 < b.r * 1.7 && (
                      <text x={b.cx} y={b.cy + LABEL * 0.35} fontSize={LABEL} textAnchor="middle" className="pointer-events-none fill-foreground">
                        {b.label}
                      </text>
                    )}
                  </g>
                </g>
              ))}
            </g>
          </svg>
          <figcaption className="text-xs text-muted-foreground">
            Each bubble holds that much CO₂ as a gas at 25 °C (1 kg fills 0.56 m³), at the same scale as the {scene.reference.label.split(',')[0]}. Other greenhouse
            gases are counted as the CO₂ that warms as much.
          </figcaption>
        </figure>

        <ul className="max-h-[320px] space-y-0.5 overflow-y-auto" onMouseLeave={() => setActive(null)}>
          {scene.bubbles.map((b) => (
            <li
              key={b.key}
              onMouseEnter={() => setActive(b.key)}
              className={`flex items-baseline justify-between gap-3 rounded px-2 py-1 text-sm ${active === b.key ? 'bg-muted' : ''}`}
            >
              <span className={`truncate ${b.muted ? 'text-muted-foreground' : ''}`} title={b.label}>{b.label}</span>
              <span className="shrink-0 font-mono text-xs text-muted-foreground">
                {about}{formatCarbon(b.kgCO2e)} · {formatShare(b.kgCO2e / total)}
              </span>
            </li>
          ))}
        </ul>
      </div>
    </div>
  );
}
