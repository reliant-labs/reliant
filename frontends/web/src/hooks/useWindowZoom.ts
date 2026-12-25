import { useEffect, useState } from "react";

/** The page's zoom: CSS pixels per screen point, 1 unzoomed. */
function readWindowZoom(): number {
  const { outerWidth, innerWidth } = window;
  if (!(outerWidth > 0) || !(innerWidth > 0)) return 1;
  // Two decimals: the two widths round apart by a pixel at some window sizes.
  return Math.round((outerWidth / innerWidth) * 100) / 100 || 1;
}

/**
 * How far View › Zoom In / Zoom Out has zoomed the page: CSS pixels per screen
 * point (2 at 200%, 0.5 at 50%), 1 unzoomed. What must clear chrome the OS
 * draws in screen points, such as macOS's window buttons, divides its CSS size
 * by it. Read from the window's outer and inner widths, which the desktop
 * app's frameless window keeps equal until the page zooms; a zoom resizes the
 * viewport, so `resize` follows it. Meaningful in the desktop app only: a
 * browser's outer width includes its own chrome.
 */
export function useWindowZoom(): number {
  const [zoom, setZoom] = useState(readWindowZoom);
  useEffect(() => {
    const update = () => setZoom(readWindowZoom());
    window.addEventListener("resize", update);
    return () => window.removeEventListener("resize", update);
  }, []);
  return zoom;
}
