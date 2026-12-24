import { useEffect, useRef, useState } from "react";

export type StationMapScale = ReturnType<typeof useStationMapScale>;

/** The zoom chosen over the scale that fits the drawing to its frame, and what keeps its text from growing with it. */
export function useStationMapScale(sceneWidth: number) {
  const canvasRef = useRef<HTMLDivElement>(null);
  const [canvasWidth, setCanvasWidth] = useState(0);
  const [zoom, setZoom] = useState(100);
  useEffect(() => {
    const element = canvasRef.current!;
    const measure = () => setCanvasWidth(element.clientWidth);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    return () => observer.disconnect();
  }, []);
  const fitScale = canvasWidth ? Math.min(1.2, Math.max(0.85, canvasWidth / sceneWidth)) : 1;
  const renderScale = (fitScale * zoom) / 100;
  return { canvasRef, zoom, setZoom, renderScale, textScale: Math.min(1, 1.2 / renderScale) };
}
