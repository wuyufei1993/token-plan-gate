export const chartWidth = 610
export const chartHeight = 177

export function chartPointerX(event: PointerEvent) {
  const svg = event.currentTarget as SVGSVGElement
  const transform = svg.getScreenCTM()
  if (!transform) return
  return new DOMPoint(event.clientX, event.clientY).matrixTransform(transform.inverse()).x
}
