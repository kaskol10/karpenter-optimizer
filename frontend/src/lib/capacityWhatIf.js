// What a NodePool would cost all on Spot or all on-demand, compared with now.

const HOURS_PER_MONTH = 730;

export const perMonth = (perHour) => perHour * HOURS_PER_MONTH;

// whatIfOptions lists the setups to compare: now, then the ones the pool is
// not on already. `diffPerHour` is against now (negative = saves), null when
// either side has no price.
export function whatIfOptions(whatIf) {
  if (!whatIf) return [];
  const now = whatIf.current?.perHour ?? null;
  const option = (id, label, cost) => {
    const perHour = cost?.perHour ?? null;
    return {
      id,
      label,
      perHour,
      source: cost?.source || '',
      diffPerHour: perHour != null && now != null ? perHour - now : null,
      diffPercent: perHour != null && now > 0 ? Math.round(((perHour - now) / now) * 100) : null,
    };
  };
  const { spotNodes = 0, onDemandNodes = 0 } = whatIf;
  const mix = [spotNodes && `${spotNodes} spot`, onDemandNodes && `${onDemandNodes} on-demand`].filter(Boolean).join(', ');
  const options = [option('current', `Now (${mix})`, whatIf.current)];
  if (onDemandNodes > 0) options.push(option('spot', 'All on Spot', whatIf.allSpot));
  if (spotNodes > 0) options.push(option('on-demand', 'All on-demand', whatIf.allOnDemand));
  return options;
}

// riskiestType is the pool's instance type AWS takes back most often, or
// null without interruption rates.
export function riskiestType(whatIf) {
  const rated = (whatIf?.byType || []).filter((t) => t.interruption);
  if (rated.length === 0) return null;
  return rated.reduce((worst, t) => (t.interruption.band > worst.interruption.band ? t : worst));
}
