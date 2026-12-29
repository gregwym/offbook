import { apiClient, type ApiItem } from './client'
import type { LoanExtraSummary, LoanPaymentData, LoanPaymentInput, LoanProjectionInput, LoanTermData, LoanTermInput, LoanView } from '../types/loan'

export async function getLoan(accountId: number): Promise<LoanView> {
  const res = await apiClient.get<ApiItem<LoanView>>(`/accounts/${accountId}/loan`)
  return res.data.data
}

export async function createLoanTerm(accountId: number, input: LoanTermInput): Promise<LoanTermData> {
  const res = await apiClient.post<ApiItem<LoanTermData>>(`/accounts/${accountId}/loan/terms`, input)
  return res.data.data
}

export async function updateLoanTerm(accountId: number, termId: number, input: LoanTermInput): Promise<LoanTermData> {
  const res = await apiClient.patch<ApiItem<LoanTermData>>(`/accounts/${accountId}/loan/terms/${termId}`, input)
  return res.data.data
}

export async function deleteLoanTerm(accountId: number, termId: number): Promise<void> {
  await apiClient.delete(`/accounts/${accountId}/loan/terms/${termId}`)
}

export async function projectLoan(accountId: number, input: LoanProjectionInput): Promise<LoanExtraSummary> {
  const res = await apiClient.post<ApiItem<LoanExtraSummary>>(`/accounts/${accountId}/loan/projection`, input)
  return res.data.data
}

export async function createLoanPayment(accountId: number, input: LoanPaymentInput): Promise<LoanPaymentData> {
  const res = await apiClient.post<ApiItem<LoanPaymentData>>(`/accounts/${accountId}/loan/payments`, input)
  return res.data.data
}

export async function updateLoanPayment(accountId: number, paymentId: number, input: LoanPaymentInput): Promise<LoanPaymentData> {
  const res = await apiClient.patch<ApiItem<LoanPaymentData>>(`/accounts/${accountId}/loan/payments/${paymentId}`, input)
  return res.data.data
}

export async function deleteLoanPayment(accountId: number, paymentId: number): Promise<void> {
  await apiClient.delete(`/accounts/${accountId}/loan/payments/${paymentId}`)
}
