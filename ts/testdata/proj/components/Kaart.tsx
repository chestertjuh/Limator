import { t } from "../lib/vertaal"

export interface KaartEigenschappen {
  titel: string
  teller: number
}

export function Kaart(eigenschappen: KaartEigenschappen) {
  const totaal = eigenschappen.teller + 1
  return <div className="kaart">{t("kaart.titel")} {totaal} Totaal hier</div>
}
