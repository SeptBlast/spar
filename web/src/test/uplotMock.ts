import type uPlot from 'uplot'

/** Stands in for uPlot, which draws on a canvas jsdom does not have. */
export const plots: { opts: uPlot.Options; data: unknown; destroyed: boolean }[] = []

export default class {
  private plot: (typeof plots)[number]
  constructor(opts: uPlot.Options, data: unknown) {
    this.plot = { opts, data, destroyed: false }
    plots.push(this.plot)
  }
  setData(data: unknown) {
    this.plot.data = data
  }
  setSize() {}
  destroy() {
    this.plot.destroyed = true
  }
}
