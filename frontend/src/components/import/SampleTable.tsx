import type { SampleRow } from '../../types/transaction'

// SampleTable shows the one or two data records that say most about the file
// under their column headings before any column is chosen. Values keep their original column
// position, including empty cells, quoted commas and line breaks. Narrow
// screens scroll inside the table only, so the column names stay beside the
// samples and the dialog itself never overflows.
export function SampleTable({ headers, samples }: { headers: string[]; samples: SampleRow[] }) {
  const rows = samples.slice(0, 2)
  if (headers.length === 0 || rows.length === 0) return null
  return (
    <div className="mb-3">
      <p className="mb-1 text-xs text-body">Rows from your file, before you choose any columns:</p>
      <div
        role="region"
        aria-label="Rows from your file"
        tabIndex={0}
        className="overflow-x-auto rounded border border-line bg-surface"
      >
        <table className="w-full min-w-[22rem] border-collapse text-left text-xs sm:text-sm">
          <thead>
            <tr className="border-b border-line">
              <th scope="col" className="sticky left-0 z-10 whitespace-nowrap bg-surface px-2 py-1.5 font-medium text-sub">
                Column
              </th>
              {rows.map((row) => (
                <th key={row.line} scope="col" className="whitespace-nowrap px-2 py-1.5 font-medium text-sub">
                  Line {row.line}
                </th>
              ))}
            </tr>
          </thead>
          <tbody className="divide-y divide-line">
            {headers.map((heading, col) => (
              <tr key={`${col}-${heading}`}>
                <th
                  scope="row"
                  className="sticky left-0 z-10 max-w-[9rem] whitespace-nowrap bg-surface px-2 py-1.5 align-top font-medium text-body sm:max-w-[13rem]"
                >
                  {heading}
                </th>
                {rows.map((row, index) => {
                  const value = row.values[col] ?? ''
                  return (
                    <td
                      key={`${row.line}-${index}-${col}`}
                      className="max-w-[10rem] whitespace-pre-wrap px-2 py-1.5 align-top text-body [overflow-wrap:anywhere] sm:max-w-[14rem]"
                    >
                      {value}
                    </td>
                  )
                })}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  )
}
