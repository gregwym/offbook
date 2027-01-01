import { expect, it } from 'vitest'
import { categoryChanges, flowPeriods, totalFlow } from './cashFlow'

const step = (from: string, to: string, inflow: string, outflow: string, net: string, complete = true) => ({ from, to, inflow, outflow, net, complete })

it('leaves out the steps before the first income or spending and adds up the rest', () => {
  const steps = [step('2026-10-01', '2026-11-01', '0', '0', '0'), step('2026-11-01', '2026-12-01', '10.10', '4', '6.10'), step('2026-12-01', '2026-12-25', '0', '1.05', '-1.05', false)]
  const shown = flowPeriods(steps, 'month', '2026-11-20')
  expect(shown.map((p) => [p.label, p.tick])).toEqual([['November 2026', 'Nov ’26'], ['Dec 1 – Dec 24, 2026', 'Dec ’26']])
  expect(totalFlow(shown)).toMatchObject({ net: '5.05', outflow: '5.05', complete: false })
  expect(totalFlow(shown).other_outflows).toEqual([])
  const fixed = (amount: string) => ({ key: 'fixed_assets', name: 'Fixed assets', amount, complete: true })
  const debt = { key: 'debt', name: 'Debt repayment', amount: '9', complete: false }
  expect(totalFlow([{ ...shown[0], other_outflows: [debt] }, { ...shown[0], other_outflows: [fixed('2.50'), debt] }, { ...shown[0], other_outflows: [fixed('1')] }]).other_outflows)
    .toEqual([fixed('3.5'), { ...debt, amount: '18' }])
  expect(flowPeriods(steps, 'month', null)).toEqual([])
})

it('lists categories of either period by how far they moved', () => {
  const c = (category_id: number | null, amount: string, complete = true) => ({ category_id, name: `c${category_id}`, amount, complete })
  const all = categoryChanges([c(1, '100'), c(2, '80'), c(3, '5', false)], [c(1, '90'), c(null, '60'), c(3, '900')])
  expect(all.map((x) => [x.category_id, x.amount, x.before, x.change])).toEqual([
    [2, '80', '0', '80'], [null, '0', '60', '-60'], [1, '100', '90', '10'], [3, '5', '900', null],
  ])
})
