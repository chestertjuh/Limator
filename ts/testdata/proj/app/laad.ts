export async function laad(): Promise<boolean> {
  const { KlantFout } = await import("../lib/fout")
  return new Error("x") instanceof KlantFout
}
