import { Suspense } from 'react'
import { PageLoader } from '../App'
import { Outlet } from 'react-router-dom'
import Header from './Header'

export default function MainLayout() {
  return (
    <div>
      <Header />
      <main className="page-main">
        <Suspense fallback={<PageLoader />}><Outlet /></Suspense>
      </main>
    </div>
  )
}
