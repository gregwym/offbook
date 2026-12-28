import { describe, expect, it } from 'vitest'
import { txDisplayName, txMatchSnippets } from './txName'

describe('txDisplayName', () => {
  it('prefers the merchant, then the cleaned description, then the raw one', () => {
    expect(txDisplayName({ merchant_name: 'Blue Bottle', description_clean: 'Sq Blue Btl', description: 'SQ *BLUE BTL 0415' })).toBe('Blue Bottle')
    expect(txDisplayName({ merchant_name: '  ', description_clean: 'Sq Blue Btl', description: 'SQ *BLUE BTL 0415' })).toBe('Sq Blue Btl')
    expect(txDisplayName({ merchant_name: null, description_clean: null, description: 'SQ *BLUE BTL 0415' })).toBe('SQ *BLUE BTL 0415')
    expect(txDisplayName({})).toBe('')
  })

  it('puts a user or rule merchant first, then the CSV display name, then the old fallback (#1117)', () => {
    const row = {
      merchant_name: 'Rainy day fund',
      csv_display_name: 'Savings transfer',
      description_clean: 'Online Transfer To Savings 123456789',
      description: 'ONLINE TRANSFER TO SAVINGS 123456789 REF 873412 INTERNET BANKING',
    }
    expect(txDisplayName(row)).toBe('Rainy day fund')
    expect(txDisplayName({ ...row, merchant_name: '  ' })).toBe('Savings transfer')
    expect(txDisplayName({ ...row, merchant_name: null, csv_display_name: '  ' })).toBe('Online Transfer To Savings 123456789')
    expect(txDisplayName({ ...row, merchant_name: null, csv_display_name: null })).toBe('Online Transfer To Savings 123456789')
    expect(txDisplayName({ csv_display_name: 'Payroll from Northwind', description: 'DEPOSIT FROM NORTHWIND PAYROLL TRACE 789654' })).toBe('Payroll from Northwind')
  })
})

describe('txMatchSnippets', () => {
  it('returns nothing without an applied search or when the visible title already shows the hit', () => {
    const row = { merchant_name: 'Example award settlement', description: 'RAW award settlement text' }
    expect(txMatchSnippets(row, '')).toEqual([])
    expect(txMatchSnippets(row, '  ')).toEqual([])
    expect(txMatchSnippets(row, 'award settlement')).toEqual([])
    expect(txMatchSnippets(row, 'Award Settlement')).toEqual([])
  })

  it('excerpts a hidden original around a hit near its tail', () => {
    const row = {
      merchant_name: 'Renamed merchant',
      description: 'Card purchase posting with a very long bank narrative before award settlement and trailing reference text',
    }
    const snippets = txMatchSnippets(row, 'award settlement')
    expect(snippets).toHaveLength(1)
    expect(snippets[0]).toMatch(/^…/)
    expect(snippets[0]).toContain('award settlement')
    expect(snippets[0]).not.toContain('Card purchase posting')
    expect(snippets[0].length).toBeLessThan(row.description.length)
  })

  it('does not repeat a hit shown in a long title that fits its column', () => {
    const row = { merchant_name: 'Monthly subscription renewal', description: 'unrelated groceries' }
    expect(txMatchSnippets(row, 'Monthly subscription renewal')).toEqual([])
    expect(txMatchSnippets(row, 'renewal')).toEqual([])
  })

  it('excerpts a long title when its hit falls outside the part shown on one line', () => {
    const title = 'Example long ordinary merchant title with many extra words before award settlement'
    const row = { merchant_name: title, description: 'unrelated groceries' }
    const shown = 'Example long ordinary merchant…'
    const snippets = txMatchSnippets(row, 'award settlement', shown)
    expect(snippets).toHaveLength(1)
    expect(snippets[0]).toContain('award settlement')
    expect(snippets[0]).not.toContain('unrelated groceries')
  })

  it('uses only the fields the server searches and keeps the original spelling', () => {
    const row = {
      merchant_name: 'Readable label',
      csv_display_name: null,
      description_clean: 'Award Settlement cleaned copy only',
      description: 'RAW posting, Award Settlement ref 12',
    }
    expect(txMatchSnippets(row, 'award settlement')).toEqual(['RAW posting, Award Settlement ref 12'])
    // description_clean is not part of the server search, so it is not a reason.
    expect(txMatchSnippets(row, 'cleaned copy')).toEqual([])
    expect(txMatchSnippets({ ...row, csv_display_name: 'CSV Award Settlement label', description: null }, 'award settlement')).toEqual(['CSV Award Settlement label'])
    expect(txMatchSnippets({ ...row, merchant_name: null, csv_display_name: 'CSV label', description: null }, 'award settlement')).toEqual([])
  })

  it('can use an explicit shown title for a trade and leaves whitespace collapsed', () => {
    const row = {
      description: 'Sale of   remaining shares\nfrom Award Settlement',
      description_clean: null,
      merchant_name: null,
      csv_display_name: null,
    }
    expect(txMatchSnippets(row, 'award settlement', 'Sell DEMO')).toEqual(['…shares from Award Settlement'])
    expect(txMatchSnippets(row, 'DEMO', 'Sell DEMO')).toEqual([])
  })
})
