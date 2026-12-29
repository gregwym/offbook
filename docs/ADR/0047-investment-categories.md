# ADR 0047: Investment activity has fixed categories

## Status

Accepted for [#939](https://github.com/gregwym/offbook/issues/939). Extends [ADR 0036](0036-transfers-by-category.md), [ADR 0038](0038-shared-category-catalog.md) and [ADR 0043](0043-one-classification-flow.md).

## Context

A buy or a sell needs no judgment: the ledger already knows what it is. It had no category, so every trade was a question for the owner in Organize, or for the AI model. There was also no category to put one in, so the model suggested new names for them.

## Decision

**The system owns these categories:** Investments, with Investment Buys and Investment Sells below it, and Interest, Dividends and Rewards below Income. They work like Income and Transfer: they can be renamed, not deleted or moved. The owner can add more below either.

Investments is for swapping money and holdings. What money earns is income, wherever the account is: the interest of a savings account and of a stablecoin are the same thing. A dividend that is reinvested is two entries, the income and a buy with its own cost.

**Trades file themselves.** `CreateTradePair` is the one place that saves a trade, whether the owner records it, a statement contains it or a bank reports it. It puts both sides under Investment Buys or Investment Sells, by the direction of the holding, unless a rule already chose a category. Trades never reach Organize or a model.

**Other investment activity follows the same order as bank transactions:** the owner's rules, a transfer the institution reports, the owner's earlier choices, the institution's own kind. A dividend or a capital gain distribution goes to Dividends, interest to Interest, fees to Fees & Charges.

**When the institution's kind is too general, the name decides.** Brokers report dividends as a "deposit", and exchanges report interest and rewards as a bare "transfer". `investmentCategory` looks for the words statements use, such as interest, dividend, reward and rebate. When the name does not tell either, the entry has no category yet, and the owner's earlier choices or a confident answer of the model file it. At a broker that answer may be Transfer. For spending it may not, because the money would drop out of reports.

**Stock that moves without cash is a transfer.** A release, withheld shares or a move between brokers is neither income nor spending. When nothing above says where it belongs, it goes to Transfer, from a bank and from a statement alike. A name that says dividend, interest or reward still decides first. Coins stay without a category, because a bare transfer of coins is often a reward.

**A bank transaction that names a card reward goes to Rewards**, such as "Cash back reward" or "Cash redemption". Plaid files these as a transfer or general income. Only whole phrases count: "Rewards" alone can be the name of an account. What the bank reports as a repayment stays one.

**AI reads the words that code does not know (2026-12-28).** A file can call a line of money "Interest Income" or "Online Transfer". Code keeps no list of such words. In an investment or crypto account these lines go to AI in the same request as the trades that need explaining, and lines with equal words and direction are one question. A line AI leaves out is imported as it is, without a category; the preview shows the file's own word and a way to change it. When the file is previewed again, a line already in the ledger is found even if AI calls it something else that time.

**An unpaired stock arrival explicitly filed under Investment Buys is a buy in reports.** A paired trade takes priority. With no payment row, a quote supplies only the buy's displayed valuation, marked as estimated, never a cash leg, payment or cost. The valuation stays an external contribution in Deposits, not Other, and the holding, balances and performance do not change with the category. A flow with no quote is still a buy with its units.

**In reports** Transfer and Investments, each with its subcategories, are neither income nor spending. Money that arrives under Income or its subcategories is income. `txn_in_uncounted_category` and `txn_in_income_category` decide this in the database, `IsUncountedCategory` and `IsIncomeCategory` in Go, and one test compares them.

**A stock split has its own category (2026-12-28).** A split adds units and a reverse split takes them away, and the holding is worth the same. As a transfer it would be a large deposit with an equal loss, and as a reward it would be income. Stock Splits, below Investments, is neither. A bank and a file that report a split both file it there, before any earlier choice of the owner for the same name. In the portfolio report it is an activity of its own, with units and no value ([ADR 0055](0055-portfolio-report.md)).

**A file's own word files the line (2026-12-28).** A line that a file, or the AI that read it, calls a dividend, interest, a reward or a fee goes through `investmentCategory` like the same activity from an institution, even when its name says none of it. It takes the same place in the order, after the owner's rules and earlier choices. Money in on a card or loan still waits for the owner. In an investment or crypto account a deposit, withdrawal or transfer of money goes to Transfer, whatever its name says: the preview showed that kind and the owner could change it. Like a transfer that a bank reports, it is decided right after the owner's rules and before earlier choices, because one description, such as "Transfer from Example Bank", can name both interest and moved money. The name still decides for a deposit that Plaid reports. At a bank the same words cover pay and cash that is spent, so there they give no category. The preview shows the kind of each line, marks the ones AI read, and lets the owner change any of them in a CSV.

## Alternatives

- *Leave trades without a category and hide them from Organize.* Then the owner cannot find or total them by category.
- *Let the owner choose which category means a buy.* It is a setting nobody needs: renaming does the same.
- *Keep dividends under Investments, or have one Investment Income category.* Then half of a tree counts and the other half does not, and interest has two places.
- *Take rewards off spending.* Most of them arrive as coins in another account, not as a refund of a purchase.
- *List the words institutions use for interest, transfers and bonuses.* Every file would bring new ones, and an unknown one would go unnoticed again.
- *Put buys and sells under Transfer.* The money does not go to another account, and the check for unmatched transfers would report each of them.

## Consequences

Migration 87 adds the categories, takes over existing ones with these names, and files the trades already in the book. A trade that has a category, or that the owner left without one, stays as it is. Migration 90 moves Dividends to Income, adds Interest and Rewards, and files the interest, dividends and rewards already in the book, except what the owner, a rule or a model decided. Migration 102 adds Stock Splits. It changes no entry.

See `TestMigration000087_FilesTradesAlreadyInTheBook`, `TestMigration000090_FilesWhatAccountsEarned`, `TestSyncItem_FilesInvestmentActivity`, `TestInvestmentCategoriesInReports`, `TestInvestmentActivity`, `TestMigration000102_StockSplitsCategory`, `TestPortfolio_StockSplit`, `TestImportFiling_StatedActivity` and `TestImportCSVSemantics_MoneyWithAnUnknownWord`.
