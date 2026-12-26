import { describe, expect, it } from 'vitest'
import { txDisplayName } from './txName'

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
