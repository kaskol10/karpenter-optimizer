// finder is the search of every list of workloads, the same as on Spend: a
// regular expression, upper and lower case alike. Plain text is one too. While
// it is half typed, such as "web(", it is looked for as it is written.
export function finder(text = '') {
  const t = text.trim();
  if (!t) return () => true;
  let test;
  try {
    const re = new RegExp(t, 'i');
    test = (s) => re.test(s);
  } catch {
    test = (s) => s.toLowerCase().includes(t.toLowerCase());
  }
  return (...names) => names.some((s) => Boolean(s) && test(s));
}

// The names Kubernetes gives to pods, as podShapes in internal/api/spent_pod.go.
const POD_SHAPES = [/^(.+)-[bcdfghjklmnpqrstvwxz2456789]{5}$/, /^(.+)-[a-z0-9]{5,10}-[bcdfghjklmnpqrstvwxz2456789]{5}$/, /^(.+)-\d{1,4}$/];

// workloadsFound is the workloads that the text finds, by their name or by
// namespace/name. When it finds none and is the name of a pod, such as
// web-7d9c5f6b8-x2x4z, it is the workload of that pod.
export function workloadsFound(workloads, text = '') {
  const found = finder(text);
  const list = workloads.filter((w) => found(w.name, `${w.namespace}/${w.name}`));
  if (list.length > 0) return list;
  const [pod, namespace] = text.trim().toLowerCase().split('/').reverse();
  for (const shape of POD_SHAPES) {
    const name = pod.match(shape)?.[1];
    const of = name ? workloads.filter((w) => w.name === name && (!namespace || w.namespace === namespace)) : [];
    if (of.length > 0) return of;
  }
  return [];
}

export const FIND_HINT = 'Part of a name, or a regular expression such as ^web|worker$ or ^shop/';
