import { Navigate, Route, Routes } from 'react-router-dom'
import AdminApp from './admin/AdminApp'
import ConsoleApp from './console/ConsoleApp'

export default function App() {
  return (
    <Routes>
      {/* admin 域是运营域：根路径必须直达运营后台登录页。
          /console 只是运营侧遗留的租户数据页，不能作为默认落地页，
          否则运营方会被拦在 cw- 令牌页且找不到进后台的入口。 */}
      <Route path="/" element={<Navigate to="/admin" replace />} />
      <Route path="/admin/*" element={<AdminApp />} />
      <Route path="/console/*" element={<ConsoleApp />} />
      <Route path="*" element={<Navigate to="/admin" replace />} />
    </Routes>
  )
}
