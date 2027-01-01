import React from 'react';

export function PathLink({ path, onOpenPath, children }) {
  const open = (e) => {
    if (!onOpenPath || e.metaKey || e.ctrlKey || e.shiftKey) return;
    e.preventDefault();
    onOpenPath(path);
  };
  return <a href={path} onClick={open} className="text-primary hover:underline">{children}</a>;
}
