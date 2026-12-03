export interface Klant {
  naam: string
  adres: string
}

export async function haalKlant(id: number): Promise<Klant> {
  const antwoord = await fetch("/api/klant/" + id)
  return (await antwoord.json()) as Klant
}

export function bewaarKlant(klant: Klant) {
  return fetch("/api/klant", { method: "POST", body: JSON.stringify({ naam: klant.naam, telling: 1 }) })
}
