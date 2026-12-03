// A source-reading check, like the tests of a real project: it looks for code fragments in literals.
import { readFileSync as lees } from "node:fs"
import toets from "node:test"
import stel from "node:assert/strict"

const bron = lees("../components/Kaart.tsx")
export const proeven = [
  /export function Kaart\(/.test(bron),
  bron.includes("<Kaart titel"),
  bron.includes("KaartEigenschappen"),
  bron.includes("totaal"),
  bron.includes(`const v = reken(2)`),
]
export const melding = "reken: opnieuw"
export const klaar = "uitkomst: klaar voor vandaag"

// A title, an assertion message and an expected value are not searched in source text: they stay as written.
toets("KaartEigenschappen in de titel", () => {
  stel.equal(String(proeven.length), "KaartEigenschappen(", "KaartEigenschappen in de melding")
})
