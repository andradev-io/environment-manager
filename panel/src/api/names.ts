// The hub's rule for API token names and webhook subscription names
// (decision D8): 1 to 64 characters, the first a letter or digit, the rest
// letters, digits, dot, underscore or dash. The panel checks it before
// sending so the form can say what is wrong; the hub still decides.
const RESOURCE_NAME = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/

export function isValidResourceName(name: string): boolean {
  return RESOURCE_NAME.test(name)
}
