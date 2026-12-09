import type { ProfileDetailResponse, ProfileInstance } from '../api/types'

// The profile page is built from the inventory each machine uploads, and a
// machine uploads its new inventory only after it has answered a write. A
// read of the page right after a write can therefore still show the profile
// as it was. The page lays the writes the hub confirmed (a 2xx: the machine
// applied them) over what it read, until a read shows them. Only names are
// kept here, never a value.

// ProfileWrite is one confirmed write: a variable set or unset, or the
// profile deleted on one machine.
export type ProfileWrite =
  | { kind: 'set' | 'unset'; profile: string; machine: string; variable: string }
  | { kind: 'delete'; profile: string; machine: string }

// onSameTarget says whether a write on (profile, machine, variable) acts on
// what write acts on; a missing variable stands for the machine's whole
// profile, which every write on it touches.
function onSameTarget(write: ProfileWrite, profile: string, machine: string, variable?: string): boolean {
  if (write.profile !== profile || write.machine !== machine) {
    return false
  }
  return variable === undefined || write.kind === 'delete' || write.variable === variable
}

// recordWrite adds a confirmed write. It replaces the earlier writes on the
// same variable (a delete: on the machine's whole profile), so only the last
// one says what the machine holds.
export function recordWrite(writes: readonly ProfileWrite[], write: ProfileWrite): ProfileWrite[] {
  const variable = write.kind === 'delete' ? undefined : write.variable
  return [...writes.filter((w) => !onSameTarget(w, write.profile, write.machine, variable)), write]
}

// forgetWrites drops the writes on one variable (on the machine's whole
// profile when variable is missing) after a write there failed: a failed
// write (a relay timeout) may or may not have landed, so only a read can say
// what the machine holds now.
export function forgetWrites(
  writes: readonly ProfileWrite[],
  profile: string,
  machine: string,
  variable?: string,
): ProfileWrite[] {
  return writes.filter((w) => !onSameTarget(w, profile, machine, variable))
}

function varNamesOf(instance: ProfileInstance | undefined): string[] {
  return instance?.varNames ?? []
}

// isShown says whether a read of the profile already shows write.
function isShown(read: ProfileDetailResponse, write: ProfileWrite): boolean {
  const instance = (read.instances ?? []).find((i) => i.machine === write.machine)
  switch (write.kind) {
    case 'set':
      return varNamesOf(instance).includes(write.variable)
    case 'unset':
      return !varNamesOf(instance).includes(write.variable)
    case 'delete':
      return instance === undefined
  }
}

// pendingWrites keeps the writes on the read profile that the read does not
// show yet. A write the read shows is dropped: from then on the hub's view
// is the page's, later changes made elsewhere included.
export function pendingWrites(read: ProfileDetailResponse, writes: readonly ProfileWrite[]): ProfileWrite[] {
  return writes.filter((w) => w.profile === read.name && !isShown(read, w))
}

// insertSorted adds name to names in order: the hub sends each machine's
// variable names sorted.
function insertSorted(names: readonly string[], name: string): string[] {
  const at = names.findIndex((n) => n > name)
  return at < 0 ? [...names, name] : [...names.slice(0, at), name, ...names.slice(at)]
}

function applyWrite(instances: ProfileInstance[], write: ProfileWrite): ProfileInstance[] {
  if (write.kind === 'delete') {
    return instances.filter((i) => i.machine !== write.machine)
  }
  return instances.map((instance) => {
    if (instance.machine !== write.machine) {
      return instance
    }
    const names = varNamesOf(instance)
    const listed = names.includes(write.variable)
    if (write.kind === 'set') {
      return listed ? instance : { ...instance, varNames: insertSorted(names, write.variable) }
    }
    return listed ? { ...instance, varNames: names.filter((n) => n !== write.variable) } : instance
  })
}

// applyWrites lays the confirmed writes on the read profile over the read,
// in the order they were confirmed.
export function applyWrites(read: ProfileDetailResponse, writes: readonly ProfileWrite[]): ProfileDetailResponse {
  const mine = writes.filter((w) => w.profile === read.name)
  if (mine.length === 0) {
    return read
  }
  return { ...read, instances: mine.reduce(applyWrite, read.instances ?? []) }
}
