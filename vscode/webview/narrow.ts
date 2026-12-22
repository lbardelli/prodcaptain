// Whether the panel is narrow (ADR-017): below 600px the Run screen and the
// others become one column. The width is the window's, which is the panel's.
import { useEffect, useState } from 'react';

export const NARROW_WIDTH = 600;

export function useNarrow(): boolean {
  const [narrow, setNarrow] = useState(() => window.innerWidth > 0 && window.innerWidth < NARROW_WIDTH);
  useEffect(() => {
    const onResize = () => setNarrow(window.innerWidth > 0 && window.innerWidth < NARROW_WIDTH);
    window.addEventListener('resize', onResize);
    return () => window.removeEventListener('resize', onResize);
  }, []);
  return narrow;
}
