import { reken } from "../lib/reken"

export interface Acties {
  reken: (waarde: number) => number
}

export const acties: Acties = { reken }
