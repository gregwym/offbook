import { Link, type LinkProps } from 'react-router-dom'
import { useOriginState } from '../lib/origin'

// DetailLink opens what is behind a figure or a row, and lets that page lead
// back here.
export const DetailLink = (props: LinkProps) => <Link state={useOriginState()} {...props} />
