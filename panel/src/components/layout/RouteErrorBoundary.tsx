import { Component } from 'react'
import type { ReactNode } from 'react'
import { content } from '../../content'
import { ErrorState } from '../common/ErrorState'

interface RouteErrorBoundaryProps {
  children: ReactNode
}

interface RouteErrorBoundaryState {
  failed: boolean
}

// RouteErrorBoundary keeps a page's render error inside that page: the shell
// (navigation, logout) stays usable instead of the whole app unmounting to a
// blank screen. Shell keys it by path, so opening another page starts clean.
// React itself reports the caught error; nothing here logs page data.
export class RouteErrorBoundary extends Component<RouteErrorBoundaryProps, RouteErrorBoundaryState> {
  state: RouteErrorBoundaryState = { failed: false }

  static getDerivedStateFromError(): RouteErrorBoundaryState {
    return { failed: true }
  }

  private retry = () => {
    this.setState({ failed: false })
  }

  render() {
    if (this.state.failed) {
      return <ErrorState message={content.common.pageError} onRetry={this.retry} />
    }
    return this.props.children
  }
}
