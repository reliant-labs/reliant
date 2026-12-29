import { useEffect, useState } from "react";

/** The page's zoom: screen points per CSS pixel, 1 unzoomed. */
function readWindowZoom(): number {
  const zoom = window.electronAPI?.getZoomFactor?.();
  return zoom && zoom > 0 ? zoom : 1;
}

/**
 * How far View › Zoom In / Zoom Out has zoomed the page: screen points per CSS
 * pixel (2 at 200%, 0.5 at 50%), 1 unzoomed. What must clear chrome the OS
 * draws in screen points, such as macOS's window buttons, divides its CSS size
 * by it. A zoom resizes the viewport, so `resize` follows it.
 *
 * The desktop app says it. Do not work it out from outerWidth / innerWidth: on
 * a Mac whose window had been resized that gave 1.6 for an unzoomed page, and
 * the logo sat under the window buttons (REL-50). Always 1 in a browser, whose
 * own zoom moves nothing the OS draws over the page.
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
