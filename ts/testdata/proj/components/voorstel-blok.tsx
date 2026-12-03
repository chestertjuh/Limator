import type { Voorstel } from "../lib/voorstel"

export function Voorstel(): JSX.Element {
  const v: Voorstel = { id: 1 }
  return <div>{v.id}</div>
}
