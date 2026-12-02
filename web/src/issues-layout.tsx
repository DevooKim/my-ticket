import { Outlet, useParams } from '@tanstack/react-router'
import { IssueList } from './issue-list'

// The list stays mounted while an issue is open, so grouping, filters and the page survive row clicks.
export function IssuesLayout() {
  const { ref } = useParams({ strict: false })
  return <div className="issues-layout" data-detail={ref === undefined ? undefined : ''}>
    <IssueList />
    <Outlet />
  </div>
}
