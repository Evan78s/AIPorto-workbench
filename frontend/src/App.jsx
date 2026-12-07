import { Navigate, Route, Routes } from 'react-router-dom'
import AdminApp from './admin/AdminApp'

export default function App() {
  return (
    <Routes>
      {/* admin 域是纯运营域：根路径与所有未知路径都直达运营后台登录页。
          注册用户中心在 www 域（frontend-user，邮箱登录），此处不再提供任何客户页面；
          历史上的运营侧遗留客户控制台已整体下线。 */}
      <Route path="/" element={<Navigate to="/admin" replace />} />
      <Route path="/admin/*" element={<AdminApp />} />
      <Route path="*" element={<Navigate to="/admin" replace />} />
    </Routes>
  )
}
