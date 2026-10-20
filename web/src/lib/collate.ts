/** One shared collator for UI ordering: numeric ("app2" < "app10") and case-insensitive. */
export const collator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' })

export const compareText = collator.compare
