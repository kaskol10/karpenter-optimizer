// Helpers for "When the GPUs work" on the Costs page (GET /costs/gpu-hours).
// The hours come in UTC and are shown in the time of the browser.
import { busyText } from './nodes';

const HOUR = 3600000;
const two = (n) => String(n).padStart(2, '0');
const dayKey = (d) => `${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())}`;

// level is how dark an hour is drawn: null without GPUs, 0 when none of them
// worked, up to 4.
export function level(hour) {
  if (!hour) return null;
  if (hour.topPercent < 1) return 0;
  return hour.busyPercent < 10 ? 1 : hour.busyPercent < 30 ? 2 : hour.busyPercent < 60 ? 3 : 4;
}

const time = (h) => `${two(h)}:00`;

export function hourLabel(day, h, hour) {
  const when = `${day}, ${time(h)}`;
  if (!hour) return `${when}: no GPU node`;
  const gpus = Math.max(Math.round(hour.gpus), 1);
  const of = `${gpus} ${gpus === 1 ? 'GPU' : 'GPUs'}`;
  return hour.topPercent < 1 ? `${when}: ${of}, did nothing` : `${when}: ${of}, worked ${busyText(hour.busyPercent)} of the time`;
}

// week is a row per day, the oldest first, with its 24 hours. Days without any
// GPU in between are kept: they say something too.
export function week(hours) {
  const rows = new Map();
  if (hours.length === 0) return [];
  const first = new Date(hours[0].at);
  const last = dayKey(new Date(hours.at(-1).at));
  const day = new Date(first.getFullYear(), first.getMonth(), first.getDate(), 12);
  for (let i = 0; i < 9; i += 1) {
    const key = dayKey(day);
    rows.set(key, {
      key,
      label: day.toLocaleDateString('en-US', { weekday: 'short', day: 'numeric' }),
      cells: Array(24).fill(null),
    });
    if (key === last) break;
    day.setDate(day.getDate() + 1);
  }
  hours.forEach((h) => {
    const at = new Date(h.at);
    const row = rows.get(dayKey(at));
    if (row) row.cells[at.getHours()] = h;
  });
  return [...rows.values()];
}

// quietText is a stretch in which no GPU ever worked, in the time of the browser.
export function quietText(q, now = new Date()) {
  if (q.fromHour === q.toHour) return 'at any hour';
  const from = new Date(now);
  from.setUTCHours(q.fromHour, 0, 0, 0);
  const to = new Date(from.getTime() + ((q.toHour - q.fromHour + 24) % 24) * HOUR);
  const clock = (d) => `${two(d.getHours())}:${two(d.getMinutes())}`;
  return `from ${clock(from)} to ${clock(to)}`;
}

export function headline(data) {
  return `The GPUs worked ${busyText(data.busyPercent)} of the time they ran`;
}
