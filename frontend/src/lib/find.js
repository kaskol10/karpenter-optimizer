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

// findsWorkload looks at the name and at namespace/name.
export const findsWorkload = (found, w) => found(w.name, `${w.namespace}/${w.name}`);

export const FIND_HINT = 'Part of a name, or a regular expression such as ^web|worker$ or ^shop/';
