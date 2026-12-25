package plaid

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strings"

	"github.com/plaid/plaid-go/v40/plaid"
)

func (c *SDKClient) FetchInstitutionName(ctx context.Context, institutionID string) (string, error) {
	req := plaid.NewInstitutionsGetByIdRequest(institutionID, c.countryCode)
	result, _, err := c.api.PlaidApi.InstitutionsGetById(ctx).InstitutionsGetByIdRequest(*req).Execute()
	institution := result.GetInstitution()
	return institution.GetName(), err
}

func (c *SDKClient) CreateLinkToken(ctx context.Context, userID int64, product LinkProduct) (LinkToken, error) {
	req := plaid.NewLinkTokenCreateRequest(c.clientName, c.language, c.countryCode)
	req.SetUser(*plaid.NewLinkTokenCreateRequestUser(fmt.Sprintf("user-%d", userID)))
	req.SetProducts([]plaid.Products{plaid.Products(product)})
	if product == LinkTransactions {
		transactions := plaid.NewLinkTokenTransactions()
		transactions.SetDaysRequested(plaidMaxTransactionHistoryDays)
		req.SetTransactions(*transactions)
		req.SetOptionalProducts([]plaid.Products{plaid.PRODUCTS_IDENTITY})
		req.SetAdditionalConsentedProducts([]plaid.Products{plaid.PRODUCTS_INVESTMENTS, plaid.PRODUCTS_LIABILITIES})
	}
	return c.createLinkToken(ctx, req)
}

func (c *SDKClient) CreateUpdateLinkToken(ctx context.Context, userID int64, accessToken string, additional []LinkProduct) (LinkToken, error) {
	req := plaid.NewLinkTokenCreateRequest(c.clientName, c.language, c.countryCode)
	req.SetUser(*plaid.NewLinkTokenCreateRequestUser(fmt.Sprintf("user-%d", userID)))
	req.SetAccessToken(accessToken)
	if len(additional) > 0 {
		products := make([]plaid.Products, len(additional))
		for i, product := range additional {
			products[i] = plaid.Products(product)
		}
		req.SetAdditionalConsentedProducts(products)
	}
	// Update mode omits `products` per Plaid's Link update-mode contract.
	return c.createLinkToken(ctx, req)
}

func (c *SDKClient) createLinkToken(ctx context.Context, req *plaid.LinkTokenCreateRequest) (LinkToken, error) {
	if c.redirectURI != "" {
		req.SetRedirectUri(c.redirectURI)
	}

	call := c.api.PlaidApi.LinkTokenCreate(ctx)
	countries := req.CountryCodes
	var notice string
	for {
		req.SetCountryCodes(countries)
		resp, _, err := call.LinkTokenCreateRequest(*req).Execute()
		if err == nil {
			return LinkToken{Token: resp.GetLinkToken(), Expiration: resp.GetExpiration(), Notice: notice}, nil
		}
		details := logLinkTokenFailure(req, err)
		// Production only offers countries enabled for the Plaid account, and every
		// requested product must be enabled in each listed country. Ask for the US
		// alone with the same products: if that works, only Canada was missing
		// something; if not, the problem is shared and the product steps below apply
		// to both countries.
		if len(countries) > 1 && isInvalidInputError(details) {
			req.SetCountryCodes([]plaid.CountryCode{plaid.COUNTRYCODE_US})
			resp, _, err = call.LinkTokenCreateRequest(*req).Execute()
			if err == nil {
				return LinkToken{Token: resp.GetLinkToken(), Expiration: resp.GetExpiration(), Notice: strings.TrimSpace(canadaUnavailableNotice + " " + notice)}, nil
			}
			details = logLinkTokenFailure(req, err)
		}
		if details.GetErrorCode() != invalidProductCode || !slices.Contains(req.Products, plaid.PRODUCTS_TRANSACTIONS) {
			return LinkToken{}, safeLinkTokenError(details)
		}
		// INVALID_PRODUCT does not reliably identify the unavailable add-on.
		// Keep the required product and try each consent separately before giving up.
		switch {
		case len(req.OptionalProducts) > 0:
			req.OptionalProducts = nil
		case len(req.AdditionalConsentedProducts) == 2:
			req.SetAdditionalConsentedProducts([]plaid.Products{plaid.PRODUCTS_INVESTMENTS})
			notice = "This connection won’t request credit and loan details or holder names."
		case slices.Contains(req.AdditionalConsentedProducts, plaid.PRODUCTS_INVESTMENTS):
			req.SetAdditionalConsentedProducts([]plaid.Products{plaid.PRODUCTS_LIABILITIES})
			notice = "This connection won’t request investments or holder names."
		case len(req.AdditionalConsentedProducts) > 0:
			req.AdditionalConsentedProducts = nil
			notice = "Only bank and card transactions were requested."
		default:
			return LinkToken{}, safePlaidDiagnostic("Plaid rejected the connection request with only bank transactions. Share this message with your Offbook administrator.", details)
		}
	}
}

// Every rejected attempt is logged so the server log shows why Plaid refused
// Link and which countries and products that attempt asked for. Only checked
// diagnostics go in: Plaid's free text and unchecked fields can carry account
// names or tokens, so they stay out of the log as they stay out of the page.
func logLinkTokenFailure(req *plaid.LinkTokenCreateRequest, err error) plaid.PlaidError {
	details, parseErr := plaid.ToPlaidError(err)
	errorType, code, requestID, reason := "unstructured", "-", "-", "Plaid returned no structured error"
	if parseErr == nil {
		if details.ErrorType.IsValid() {
			errorType = string(details.ErrorType)
		}
		if c := details.GetErrorCode(); linkErrorCodePattern.MatchString(c) {
			code = c
		}
		if id := details.GetRequestId(); linkRequestIDPattern.MatchString(id) {
			requestID = id
		}
		reason = linkRejectionReasons[code]
		if reason == "" {
			reason = "see Plaid's error reference or the Dashboard log for this request ID"
		}
	}
	log.Printf("plaid link token: rejected countries=%v update=%t products=%v optional=%v consented=%v error_type=%s error_code=%s request_id=%s reason=%q",
		req.CountryCodes, req.GetAccessToken() != "", req.Products, req.OptionalProducts, req.AdditionalConsentedProducts,
		errorType, code, requestID, reason)
	return details
}

// Fixed explanations for the rejections Link setup has hit, from
// https://plaid.com/docs/errors/invalid-input/.
var linkRejectionReasons = map[string]string{
	invalidProductCode:           "a requested product is not enabled for every listed country",
	"INVALID_LINK_CUSTOMIZATION": "the Plaid Dashboard Link customization does not fit this request (countries, language or Data Transparency use case)",
}

func isInvalidInputError(details plaid.PlaidError) bool {
	switch details.GetErrorType() {
	case plaid.PLAIDERRORTYPE_INVALID_INPUT, plaid.PLAIDERRORTYPE_INVALID_REQUEST:
		return true
	}
	return false
}

const (
	canadaUnavailableNotice        = "Canadian banks aren’t available on this Plaid account yet."
	invalidProductCode             = "INVALID_PRODUCT"
	plaidMaxTransactionHistoryDays = 730
)

var (
	linkErrorCodePattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
	linkRequestIDPattern = regexp.MustCompile(`^[A-Za-z0-9]{1,32}$`)
)

// Link errors are displayed in the connection picker. Keep only machine
// diagnostics from Plaid; the SDK error and free-text fields can carry secrets.
func safeLinkTokenError(details plaid.PlaidError) error {
	return safePlaidDiagnostic("Plaid couldn’t start the connection. Try again. If it still fails, share this message with your Offbook administrator.", details)
}

func safePlaidDiagnostic(message string, details plaid.PlaidError) error {
	code := details.GetErrorCode()
	if linkErrorCodePattern.MatchString(code) {
		message += "\nPlaid error: " + code
	} else if details.ErrorType.IsValid() {
		message += "\nPlaid error: " + string(details.ErrorType)
	}
	if id := details.GetRequestId(); linkRequestIDPattern.MatchString(id) {
		message += "\nPlaid request ID: " + id
	}
	return errors.New(message)
}

// itemNotFoundCode is Plaid's answer for a connection that was removed before
// or whose access the owner withdrew at the bank
// (https://plaid.com/docs/errors/item/#item_not_found).
const itemNotFoundCode = "ITEM_NOT_FOUND"

func (c *SDKClient) RemoveItem(ctx context.Context, accessToken string) error {
	ctx, cancel := context.WithTimeout(ctx, c.removeTimeout)
	defer cancel()
	req := plaid.NewItemRemoveRequest(accessToken)
	_, _, err := c.api.PlaidApi.ItemRemove(ctx).ItemRemoveRequest(*req).Execute()
	if err == nil {
		return nil
	}
	details, _ := plaid.ToPlaidError(err)
	if details.GetErrorCode() == itemNotFoundCode {
		return nil
	}
	return safePlaidDiagnostic("Plaid didn’t confirm the disconnect, so nothing changed in Offbook. Try again.", details)
}

func (c *SDKClient) ExchangePublicToken(ctx context.Context, publicToken string) (Item, error) {
	req := plaid.NewItemPublicTokenExchangeRequest(publicToken)
	resp, _, err := c.api.PlaidApi.ItemPublicTokenExchange(ctx).ItemPublicTokenExchangeRequest(*req).Execute()
	if err != nil {
		return Item{}, fmt.Errorf("plaid: item/public_token/exchange: %w", err)
	}
	return Item{
		AccessToken: resp.GetAccessToken(),
		ItemID:      resp.GetItemId(),
		// /item/public_token/exchange does not return institution details;
		// they're populated on the first FetchAccounts call instead.
	}, nil
}
