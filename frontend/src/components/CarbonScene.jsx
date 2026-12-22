import React, { useId, useMemo, useState } from 'react';
import { formatCarbon, formatShare } from '../lib/footprint';
import { CAR_KG_PER_KM, formatDrive, formatVolume, gasVolume, layoutScene } from '../lib/carbonScene';
import './CarbonScene.css';

const WIDTH = 640;
const HEIGHT = 300;
const LABEL = 11;

const fits = (text, r) => text.length * LABEL * 0.6 < r * 1.7;

// Reference draws the thing that gives the pile its scale, standing on the
// ground. It is a ruler, so it is drawn faint: it has no carbon of its own.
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
// views: [{ value, label, noun, parts: [{ key, label, kgCO2e, muted }],
// chronological }]. `noun` says what one bubble is. Views without parts are not offered. `approx` marks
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
  const choose = (value) => {
    setSelected(value);
    setActive(null);
    setRound((n) => n + 1);
  };
  const shown = scene.bubbles.find((b) => b.key === active);

  return (
    <div>
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <div>
          <p className="text-sm font-medium">
            {shown ? shown.label : 'All bubbles'}: {about}{formatCarbon((shown || { kgCO2e: total }).kgCO2e)} CO₂e
          </p>
          <p className="text-xs text-muted-foreground">
            Like driving a diesel car {formatDrive((shown || { kgCO2e: total }).kgCO2e)}. As a gas it fills {formatVolume(gasVolume((shown || { kgCO2e: total }).kgCO2e))}.
          </p>
        </div>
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
            aria-label={`${about}${formatCarbon(total)} of CO₂ equivalent drawn as ${scene.bubbles.length} bubbles of gas at real size, with a ${scene.reference.name} of ${scene.reference.size} for scale`}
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
              <g opacity="0.4">
                <Reference {...scene.reference} />
              </g>
              <text x={Math.max(scene.reference.x + scene.reference.width / 2, 48)} y={HEIGHT + 16} fontSize={LABEL} textAnchor="middle">
                for scale: {scene.reference.size}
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
                    <circle cx={b.cx} cy={b.cy} r={Math.max(b.r - 1, 0.5)} fill={b.muted ? '#94a3b8' : `url(#${gradient})`} fillOpacity={b.muted ? 0.45 : 1} className={active === b.key ? 'stroke-foreground' : undefined} strokeWidth="2" />
                    <ellipse
                      cx={b.cx - b.r * 0.35}
                      cy={b.cy - b.r * 0.45}
                      rx={b.r * 0.2}
                      ry={b.r * 0.11}
                      transform={`rotate(-35 ${b.cx - b.r * 0.35} ${b.cy - b.r * 0.45})`}
                      fill="#fff"
                      fillOpacity="0.45"
                    />
                    {fits(b.label, b.r) && (
                      <text x={b.cx} y={b.cy + LABEL * (b.r > LABEL * 2 ? -0.2 : 0.35)} fontSize={LABEL} textAnchor="middle" className="pointer-events-none fill-foreground">
                        {b.label}
                        {b.r > LABEL * 2 && (
                          <tspan x={b.cx} dy={LABEL * 1.3} fontWeight="600">{formatCarbon(b.kgCO2e)}</tspan>
                        )}
                      </text>
                    )}
                  </g>
                </g>
              ))}
            </g>
          </svg>
          <figcaption className="text-xs text-muted-foreground">
            Each bubble is the carbon of one {view.noun}: the bigger, the more carbon. The {scene.reference.name} only shows how big the bubbles would be in real life,
            not what a {scene.reference.name} emits.
            <span className="mt-1 block opacity-75">
              Size: CO₂ equivalent as a gas at 25 °C, 1 kg fills 0.56 m³. Car: fuel only, {CAR_KG_PER_KM * 1000} g per km (
              <a className="underline" href="https://impactco2.fr" target="_blank" rel="noreferrer">ADEME, Impact CO2</a>).
            </span>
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
