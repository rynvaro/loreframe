import { useEffect, useRef, useState, type PointerEvent } from "react";
import type { AssetRegion } from "../../api";
import { useAssetCopy } from "./copy";

export type Mark = { id: number; name: string; rect: AssetRegion };
type Point = { x: number; y: number };
const coordinates = ["x", "y", "width", "height"] as const;

export function validMark(rect: AssetRegion) {
  return coordinates.every(k => Number.isFinite(rect[k])) &&
    rect.x >= 0 && rect.y >= 0 && rect.width > 0 && rect.height > 0 &&
    rect.x + rect.width <= 1 && rect.y + rect.height <= 1;
}

export function MarkedImage({ src, alt, marks, onDraw, onError }: {
  src: string; alt: string; marks: { name: string; rect: AssetRegion }[];
  onDraw?: (rect: AssetRegion) => void; onError?: () => void;
}) {
  const start = useRef<{ pointerId: number; point: Point } | null>(null);
  const [drag, setDrag] = useState<AssetRegion | null>(null);
  const [loaded, setLoaded] = useState(false);
  const image = useRef<HTMLImageElement>(null);
  const [size, setSize] = useState({ width: 0, height: 0 });
  useEffect(() => {
    const element = image.current;
    if (!element) return;
    const measure = () => {
      const { width, height } = element.getBoundingClientRect();
      setSize({ width, height });
    };
    const resize = new ResizeObserver(measure);
    resize.observe(element);
    measure();
    return () => resize.disconnect();
  }, []);
  function point(event: PointerEvent<HTMLDivElement>): Point {
    const box = image.current!.getBoundingClientRect();
    const fraction = (n: number) => Math.min(10000, Math.max(0, Math.round(n * 10000)));
    return { x: fraction((event.clientX - box.left) / box.width), y: fraction((event.clientY - box.top) / box.height) };
  }
  function region(a: Point, b: Point): AssetRegion {
    return { x: Math.min(a.x, b.x) / 10000, y: Math.min(a.y, b.y) / 10000,
      width: Math.abs(a.x - b.x) / 10000, height: Math.abs(a.y - b.y) / 10000 };
  }
  return <div className={`lf-marked-image${onDraw ? " lf-marked-image-draw" : ""}`}
    onPointerDown={event => {
      if (!loaded || !onDraw || event.button !== 0 || start.current || event.target !== image.current) return;
      event.currentTarget.setPointerCapture(event.pointerId);
      start.current = { pointerId: event.pointerId, point: point(event) };
    }}
    onPointerMove={event => {
      if (start.current?.pointerId === event.pointerId) setDrag(region(start.current.point, point(event)));
    }}
    onPointerUp={event => {
      if (start.current?.pointerId !== event.pointerId) return;
      const next = region(start.current.point, point(event));
      start.current = null;
      setDrag(null);
      if (validMark(next)) onDraw?.(next);
    }}
    onLostPointerCapture={event => {
      if (start.current?.pointerId === event.pointerId) {
        start.current = null;
        setDrag(null);
      }
    }}>
    <img ref={image} src={src} alt={alt} draggable={false} onLoad={() => setLoaded(true)}
      onError={() => { setLoaded(false); onError?.(); }} />
    <div className="lf-object-layer" aria-hidden="true" style={size}>
    {[...marks, ...(drag ? [{ name: "", rect: drag }] : [])].map(({ name, rect }, i) => validMark(rect) && <span
      className="lf-object-box" aria-hidden="true" key={i}
      style={{ left: `${rect.x * 100}%`, top: `${rect.y * 100}%`,
        width: `${rect.width * 100}%`, height: `${rect.height * 100}%` }}>
      {name && <small>{name}</small>}
    </span>)}
    </div>
  </div>;
}

export function AnnotationFields({ src, marks, onChange, onImageError, disabled }: {
  src: string; marks: Mark[]; onChange: (marks: Mark[]) => void; onImageError: () => void; disabled: boolean;
}) {
  const copy = useAssetCopy();
  const serial = useRef(0);
  const [armed, setArmed] = useState(false);
  const add = (rect: AssetRegion) => {
    if (disabled || marks.length >= 16) return;
    onChange([...marks, { id: ++serial.current, name: "", rect }]);
  };
  return <details className="lf-annotation">
    <summary>{copy.annotate}</summary>
    <p>{copy.guidance}</p>
    {armed && !disabled && marks.length < 16 ?
      <button className="lf-product-button" type="button" onClick={() => setArmed(false)}>
        {copy.stopMarking}
      </button> :
      <button className="lf-product-button" type="button" disabled={disabled || marks.length >= 16}
        onClick={() => setArmed(true)}>{copy.startMarking}</button>}
    <MarkedImage src={src} alt={copy.preview} marks={marks} onError={onImageError}
      onDraw={armed && !disabled && marks.length < 16 ? rect => { add(rect); setArmed(false); } : undefined} />
    <button className="lf-product-button" type="button" disabled={disabled || marks.length >= 16}
      onClick={() => add({ x: .25, y: .25, width: .5, height: .5 })}>{copy.rectangle}</button>
    {marks.length > 0 && <p>{copy.position}</p>}
    {marks.map(mark => {
      const set = (next: Mark) => onChange(marks.map(row => row.id === mark.id ? next : row));
      return <fieldset className="lf-mark-fields" key={mark.id} disabled={disabled}>
        <label>{copy.label}<input value={mark.name} maxLength={64} required
          onChange={event => set({ ...mark, name: event.target.value })} /></label>
        <div className="lf-coordinate-fields">
          {coordinates.map(key => <label key={key}>{copy[key]}<input type="number" min="0" max="1" step="any" required
            value={Number.isNaN(mark.rect[key]) ? "" : mark.rect[key]}
            onChange={event => set({ ...mark, rect: { ...mark.rect, [key]: event.target.valueAsNumber } })} /></label>)}
        </div>
        <button type="button" className="lf-product-button"
          onClick={() => onChange(marks.filter(row => row.id !== mark.id))}>{copy.remove}</button>
      </fieldset>;
    })}
  </details>;
}
