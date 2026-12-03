// A lint rule in plain JavaScript, outside the tsconfig: it imports one name and reads another through any.
import { uitkomst } from "../lib/reken"

const mod = /** @type {any} */ (globalThis).mod
export const r = uitkomst()
export const s = mod.bewaarKlant
