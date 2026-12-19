export interface YamlTemplate {
  key: string
  label: string
  yaml: string
}

export const YAML_TEMPLATES: YamlTemplate[] = [
  {
    key: 'deployment',
    label: 'Deployment（无状态工作负载）',
    yaml: `apiVersion: apps/v1
kind: Deployment
metadata:
  name: demo-app
  namespace: default
  labels:
    app: demo-app
spec:
  replicas: 1
  selector:
    matchLabels:
      app: demo-app
  template:
    metadata:
      labels:
        app: demo-app
    spec:
      containers:
        - name: demo-app
          image: nginx:1.27-alpine
          ports:
            - containerPort: 80
          resources:
            requests:
              cpu: 100m
              memory: 128Mi
            limits:
              cpu: 500m
              memory: 256Mi
`,
  },
  {
    key: 'service',
    label: 'Service（ClusterIP）',
    yaml: `apiVersion: v1
kind: Service
metadata:
  name: demo-app
  namespace: default
  labels:
    app: demo-app
spec:
  type: ClusterIP
  selector:
    app: demo-app
  ports:
    - name: http
      port: 80
      targetPort: 80
      protocol: TCP
`,
  },
  {
    key: 'configmap',
    label: 'ConfigMap（配置项）',
    yaml: `apiVersion: v1
kind: ConfigMap
metadata:
  name: demo-config
  namespace: default
data:
  APP_MODE: production
  LOG_LEVEL: info
`,
  },
  {
    key: 'secret',
    label: 'Secret（Opaque）',
    yaml: `apiVersion: v1
kind: Secret
metadata:
  name: demo-secret
  namespace: default
type: Opaque
stringData:
  username: admin
  password: change-me
`,
  },
  {
    key: 'ingress',
    label: 'Ingress（七层路由）',
    yaml: `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: demo-ingress
  namespace: default
spec:
  ingressClassName: nginx
  rules:
    - host: demo.example.com
      http:
        paths:
          - path: /
            pathType: Prefix
            backend:
              service:
                name: demo-app
                port:
                  number: 80
`,
  },
  {
    key: 'pvc',
    label: 'PersistentVolumeClaim（存储卷）',
    yaml: `apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  name: demo-data
  namespace: default
spec:
  accessModes:
    - ReadWriteOnce
  resources:
    requests:
      storage: 1Gi
`,
  },
  {
    key: 'namespace',
    label: 'Namespace（命名空间）',
    yaml: `apiVersion: v1
kind: Namespace
metadata:
  name: demo-ns
  labels:
    owner: ops
`,
  },
]

export function templateByKey(key?: string): YamlTemplate {
  return YAML_TEMPLATES.find((t) => t.key === key) || YAML_TEMPLATES[0]
}

/** 把模板里的默认命名空间替换为当前选中的命名空间（仅替换第一处 namespace: default） */
export function applyDefaultNamespace(yaml: string, ns?: string): string {
  if (!ns) return yaml
  return yaml.replace('namespace: default', `namespace: ${ns}`)
}
