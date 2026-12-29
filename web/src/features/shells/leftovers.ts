import { create } from 'zustand'

/** The node shell pods the backend could not delete, until dismissed. */
export const useLeftoverShells = create<{
  messages: string[]
  add(message: string): void
  dismiss(message: string): void
}>()((set) => ({
  messages: [],
  add: (message) => set((s) => ({ messages: s.messages.includes(message) ? s.messages : [...s.messages, message] })),
  dismiss: (message) => set((s) => ({ messages: s.messages.filter((m) => m !== message) })),
}))
