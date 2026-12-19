import React from 'react'
import ReactDOM from 'react-dom/client'
import { BrowserRouter } from 'react-router-dom'
import { ConfigProvider, App as AntApp } from 'antd'
import zhCN from 'antd/locale/zh_CN'
import dayjs from 'dayjs'
import relativeTime from 'dayjs/plugin/relativeTime'
import 'dayjs/locale/zh-cn'
import './index.css'
import './shell.css'
import App from './App'

dayjs.extend(relativeTime)
dayjs.locale('zh-cn')

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <ConfigProvider
      locale={zhCN}
      theme={{
        token: {
          colorPrimary: '#1764dc',
          borderRadius: 6,
          colorText: '#172942',
          colorBorder: '#d4deea',
          colorTextSecondary: '#5d6f87',
          fontSize: 14,
        },
        components: {
          Table: { cellPaddingBlock: 10, headerBg: '#f7f8fa' },
          Menu: { itemHeight: 40, itemMarginInline: 4 },
        },
      }}
    >
      <AntApp>
        <BrowserRouter>
          <App />
        </BrowserRouter>
      </AntApp>
    </ConfigProvider>
  </React.StrictMode>,
)
