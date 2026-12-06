import React from 'react'
import { Outlet, useLocation } from 'react-router-dom'

// 单个页面渲染抛错时降级成可读卡片，而不是让整棵 React 树卸载导致全站白屏。
class ErrorBoundary extends React.Component {
  constructor(props) {
    super(props)
    this.state = { error: null }
  }

  static getDerivedStateFromError(error) {
    return { error }
  }

  componentDidCatch(error, info) {
    console.error('[Aiporto] 页面渲染异常：', error, info)
  }

  render() {
    const { error } = this.state
    if (!error) return this.props.children
    return (
      <div className="card" style={{ maxWidth: 680, margin: '24px auto' }}>
        <h2>页面加载出错了</h2>
        <p className="muted">
          这个页面在渲染时发生异常，顶部导航和其他页面不受影响：可先切到别的页面，或刷新重试。
          若持续出现，请把下面的报错信息反馈给运营方。
        </p>
        <pre className="error" style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-all' }}>
          {String(error?.message || error)}
        </pre>
        <div style={{ marginTop: 14 }}>
          <button type="button" className="btn secondary" onClick={() => window.location.reload()}>刷新页面</button>
          <a className="btn" href="/" style={{ marginLeft: 10 }}>返回首页</a>
        </div>
      </div>
    )
  }
}

// 以当前路由为 key：切换页面会重新挂载边界，自动清除上一次的错误状态。
export default function RouteErrorBoundary() {
  const location = useLocation()
  return (
    <ErrorBoundary key={location.pathname}>
      <Outlet />
    </ErrorBoundary>
  )
}
