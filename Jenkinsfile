pipeline {
    agent none

    triggers {
        // Devel build at 3am UTC (matches GitHub Actions devel.yml) and
        // devel devel image rebuild at 4am UTC (matches docker.yml build-devel job)
        cron('0 3 * * *\n0 4 * * *')
    }

    environment {
        PROJECT_NAME = 'cairnbin'
        INTERNAL_NAME = 'cairnbin'
        PROJECT_ORG = 'apimgr'
        BINDIR = 'binaries'
        RELDIR = 'binaries'
        // Go cache bind-mounted from host: GO_CACHE (mod) and GO_BUILD (build cache)

        // =========================================================================
        // GIT PROVIDER CONFIGURATION
        // Uncomment ONE block below based on your git hosting platform
        // =========================================================================

        // ----- GITHUB (default) -----
        GIT_FQDN = 'github.com'
        // Jenkins credentials ID
        GIT_TOKEN = credentials('github-token')
        REGISTRY = "ghcr.io/${PROJECT_ORG}/${INTERNAL_NAME}"
        DOCS_URL = 'https://apimgr-cairnbin.readthedocs.io/en/latest/'

        // ----- GITEA / FORGEJO (self-hosted) -----
        // GIT_FQDN = 'git.example.com'  // Your Gitea/Forgejo domain
        // GIT_TOKEN = credentials('gitea-token')  // Jenkins credentials ID
        // REGISTRY = "${GIT_FQDN}/${PROJECT_ORG}/${INTERNAL_NAME}"
        // DOCS_URL = "https://${GIT_FQDN}/${PROJECT_ORG}/${INTERNAL_NAME}/src/branch/main/docs"

        // ----- GITLAB (gitlab.com or self-hosted) -----
        // GIT_FQDN = 'gitlab.com'  // or your self-hosted GitLab domain
        // GIT_TOKEN = credentials('gitlab-token')  // Jenkins credentials ID
        // REGISTRY = "registry.${GIT_FQDN}/${PROJECT_ORG}/${INTERNAL_NAME}"
        // DOCS_URL = "https://${GIT_FQDN}/${PROJECT_ORG}/${INTERNAL_NAME}/-/tree/main/docs"

        // ----- DOCKER HUB -----
        // GIT_FQDN = 'github.com'  // Git provider (separate from registry)
        // GIT_TOKEN = credentials('github-token')
        // REGISTRY = "docker.io/${PROJECT_ORG}/${INTERNAL_NAME}"

        // =========================================================================
    }

    stages {
        stage('Setup') {
            agent { label 'amd64' }
            steps {
                script {
                    // Determine build type and version
                    if (env.TAG_NAME?.endsWith('-beta')) {
                        // Beta build (YYYYMMDDHHMMSS-beta tag) - matches beta.yml
                        env.BUILD_TYPE = 'beta'
                        env.VERSION = env.TAG_NAME
                    } else if (env.TAG_NAME) {
                        // Stable release build (tag push) - matches release.yml
                        env.BUILD_TYPE = 'release'
                        env.VERSION = env.TAG_NAME.replaceFirst('^v', '')
                    } else if (env.BRANCH_NAME == 'main' || env.BRANCH_NAME == 'master') {
                        // Devel build - matches devel.yml
                        // Devel identity is the commit being built, not a timestamp
                        env.BUILD_TYPE = 'devel'
                        env.VERSION = sh(script: 'git rev-parse --short=7 HEAD', returnStdout: true).trim()
                    } else {
                        // Other branches - dev build
                        env.BUILD_TYPE = 'dev'
                        env.VERSION = sh(script: 'date -u +"%Y%m%d%H%M%S"', returnStdout: true).trim() + '-dev'
                    }
                    env.COMMIT_ID = sh(script: 'git rev-parse --short=7 HEAD', returnStdout: true).trim()
                    env.BUILD_EPOCH = sh(script: 'date -u +%s', returnStdout: true).trim()
                    env.BUILD_DATE = sh(script: "date -u -d @${env.BUILD_EPOCH} +\"%Y-%m-%dT%H:%M:%SZ\"", returnStdout: true).trim()
                    // OFFICIAL_SITE (optional): site.txt wins; otherwise use Jenkins credentials or leave empty
                    // Never guess or assume - must be explicitly defined by user
                    env.OFFICIAL_SITE = sh(script: 'bash scripts/validate-official-site.sh', returnStdout: true).trim()
                    env.LDFLAGS = "-s -w -X 'main.Version=${env.VERSION}' -X 'main.CommitID=${env.COMMIT_ID}' -X 'main.BuildEpoch=${env.BUILD_EPOCH}' -X 'main.OfficialSite=${env.OFFICIAL_SITE}'"
                    env.HAS_CLI = sh(script: '[ -d src/client ] && echo true || echo false', returnStdout: true).trim()
                    env.PROJECT_TMP_DIR = sh(script: 'printf %s "${TMPDIR:-$HOME/.local/tmp}/apimgr/cairnbin"', returnStdout: true).trim()
                    env.GO_CACHE = env.PROJECT_TMP_DIR + '/go/mod'
                    env.GO_BUILD = env.PROJECT_TMP_DIR + '/go/build'
                    env.BINBUILD_DIR = env.PROJECT_TMP_DIR + '/go/bin'
                }
                sh 'mkdir -p ${BINDIR} ${GO_CACHE} ${GO_BUILD} ${BINBUILD_DIR} ${PROJECT_TMP_DIR}/runs'
                echo "Build type: ${BUILD_TYPE}, Version: ${VERSION}"
            }
        }

        stage('API snapshot drift') {
            agent { label 'amd64' }
            steps {
                sh '''
                    timeout -k 30 3600 docker run --rm --no-healthcheck --memory=8g --cpus=2 --cpu-shares=256 \
                        --name "${PROJECT_NAME}-$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)" \
                        -v "$WORKSPACE:/app" \
                        -v "$PROJECT_TMP_DIR:$PROJECT_TMP_DIR" \
                        -v "$GO_CACHE:/usr/local/share/go/pkg/mod" \
                        -v "$GO_BUILD:/usr/local/share/go/cache" \
                        -w /app \
                        -e PROJECT_TMP_DIR="$PROJECT_TMP_DIR" \
                        -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                        -e GOCACHE=/usr/local/share/go/cache \
                        -e CGO_ENABLED=0 \
                        -e GOFLAGS=-buildvcs=false \
                        casjaysdev/go:latest bash scripts/check-api-snapshots.sh
                '''
            }
        }

        stage('Build Server') {
            parallel {
                // Linux
                stage('Linux AMD64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            timeout -k 30 3600 docker run --rm --no-healthcheck --memory=8g --cpus=2 --cpu-shares=256 \
                                --name "${PROJECT_NAME}-$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)" \
                                -v ${WORKSPACE}:/app \
                                -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -e PROJECT_TMP_DIR=${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=linux \
                                -e GOARCH=amd64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINBUILD_DIR}/${PROJECT_NAME}-linux-amd64 ./src
                                mkdir -p binaries && cp "${BINBUILD_DIR}/cairnbin-linux-amd64" binaries/
                        '''
                        stash name: 'server-linux-amd64', includes: 'binaries/cairnbin-linux-amd64'
                    }
                }
                stage('Linux ARM64') {
                    agent { label 'arm64' }
                    steps {
                        sh '''
                            timeout -k 30 3600 docker run --rm --no-healthcheck --memory=8g --cpus=2 --cpu-shares=256 \
                                --name "${PROJECT_NAME}-$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)" \
                                -v ${WORKSPACE}:/app \
                                -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -e PROJECT_TMP_DIR=${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=linux \
                                -e GOARCH=arm64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINBUILD_DIR}/${PROJECT_NAME}-linux-arm64 ./src
                                mkdir -p binaries && cp "${BINBUILD_DIR}/cairnbin-linux-arm64" binaries/
                        '''
                        stash name: 'server-linux-arm64', includes: 'binaries/cairnbin-linux-arm64'
                    }
                }
                // Darwin (macOS)
                stage('Darwin AMD64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            timeout -k 30 3600 docker run --rm --no-healthcheck --memory=8g --cpus=2 --cpu-shares=256 \
                                --name "${PROJECT_NAME}-$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)" \
                                -v ${WORKSPACE}:/app \
                                -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -e PROJECT_TMP_DIR=${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=darwin \
                                -e GOARCH=amd64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINBUILD_DIR}/${PROJECT_NAME}-darwin-amd64 ./src
                                mkdir -p binaries && cp "${BINBUILD_DIR}/cairnbin-darwin-amd64" binaries/
                        '''
                        stash name: 'server-darwin-amd64', includes: 'binaries/cairnbin-darwin-amd64'
                    }
                }
                stage('Darwin ARM64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            timeout -k 30 3600 docker run --rm --no-healthcheck --memory=8g --cpus=2 --cpu-shares=256 \
                                --name "${PROJECT_NAME}-$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)" \
                                -v ${WORKSPACE}:/app \
                                -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -e PROJECT_TMP_DIR=${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=darwin \
                                -e GOARCH=arm64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINBUILD_DIR}/${PROJECT_NAME}-darwin-arm64 ./src
                                mkdir -p binaries && cp "${BINBUILD_DIR}/cairnbin-darwin-arm64" binaries/
                        '''
                        stash name: 'server-darwin-arm64', includes: 'binaries/cairnbin-darwin-arm64'
                    }
                }
                // Windows
                stage('Windows AMD64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            timeout -k 30 3600 docker run --rm --no-healthcheck --memory=8g --cpus=2 --cpu-shares=256 \
                                --name "${PROJECT_NAME}-$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)" \
                                -v ${WORKSPACE}:/app \
                                -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -e PROJECT_TMP_DIR=${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=windows \
                                -e GOARCH=amd64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINBUILD_DIR}/${PROJECT_NAME}-windows-amd64.exe ./src
                                mkdir -p binaries && cp "${BINBUILD_DIR}/cairnbin-windows-amd64.exe" binaries/
                        '''
                        stash name: 'server-windows-amd64.exe', includes: 'binaries/cairnbin-windows-amd64.exe'
                    }
                }
                stage('Windows ARM64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            timeout -k 30 3600 docker run --rm --no-healthcheck --memory=8g --cpus=2 --cpu-shares=256 \
                                --name "${PROJECT_NAME}-$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)" \
                                -v ${WORKSPACE}:/app \
                                -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -e PROJECT_TMP_DIR=${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=windows \
                                -e GOARCH=arm64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINBUILD_DIR}/${PROJECT_NAME}-windows-arm64.exe ./src
                                mkdir -p binaries && cp "${BINBUILD_DIR}/cairnbin-windows-arm64.exe" binaries/
                        '''
                        stash name: 'server-windows-arm64.exe', includes: 'binaries/cairnbin-windows-arm64.exe'
                    }
                }
                // FreeBSD
                stage('FreeBSD AMD64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            timeout -k 30 3600 docker run --rm --no-healthcheck --memory=8g --cpus=2 --cpu-shares=256 \
                                --name "${PROJECT_NAME}-$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)" \
                                -v ${WORKSPACE}:/app \
                                -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -e PROJECT_TMP_DIR=${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=freebsd \
                                -e GOARCH=amd64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINBUILD_DIR}/${PROJECT_NAME}-freebsd-amd64 ./src
                                mkdir -p binaries && cp "${BINBUILD_DIR}/cairnbin-freebsd-amd64" binaries/
                        '''
                        stash name: 'server-freebsd-amd64', includes: 'binaries/cairnbin-freebsd-amd64'
                    }
                }
                stage('FreeBSD ARM64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            timeout -k 30 3600 docker run --rm --no-healthcheck --memory=8g --cpus=2 --cpu-shares=256 \
                                --name "${PROJECT_NAME}-$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)" \
                                -v ${WORKSPACE}:/app \
                                -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -e PROJECT_TMP_DIR=${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=freebsd \
                                -e GOARCH=arm64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINBUILD_DIR}/${PROJECT_NAME}-freebsd-arm64 ./src
                                mkdir -p binaries && cp "${BINBUILD_DIR}/cairnbin-freebsd-arm64" binaries/
                        '''
                        stash name: 'server-freebsd-arm64', includes: 'binaries/cairnbin-freebsd-arm64'
                    }
                }
            }
        }

        // CLI builds - only if src/client/ exists (matches GitHub Actions)
        stage('Build CLI') {
            when {
                expression { env.HAS_CLI == 'true' }
            }
            parallel {
                stage('CLI Linux AMD64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            timeout -k 30 3600 docker run --rm --no-healthcheck --memory=8g --cpus=2 --cpu-shares=256 \
                                --name "${PROJECT_NAME}-$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)" \
                                -v ${WORKSPACE}:/app \
                                -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -e PROJECT_TMP_DIR=${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=linux \
                                -e GOARCH=amd64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINBUILD_DIR}/${PROJECT_NAME}-cli-linux-amd64 ./src/client
                                mkdir -p binaries && cp "${BINBUILD_DIR}/cairnbin-cli-linux-amd64" binaries/
                        '''
                        stash name: 'cli-linux-amd64', includes: 'binaries/cairnbin-cli-linux-amd64'
                    }
                }
                stage('CLI Linux ARM64') {
                    agent { label 'arm64' }
                    steps {
                        sh '''
                            timeout -k 30 3600 docker run --rm --no-healthcheck --memory=8g --cpus=2 --cpu-shares=256 \
                                --name "${PROJECT_NAME}-$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)" \
                                -v ${WORKSPACE}:/app \
                                -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -e PROJECT_TMP_DIR=${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=linux \
                                -e GOARCH=arm64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINBUILD_DIR}/${PROJECT_NAME}-cli-linux-arm64 ./src/client
                                mkdir -p binaries && cp "${BINBUILD_DIR}/cairnbin-cli-linux-arm64" binaries/
                        '''
                        stash name: 'cli-linux-arm64', includes: 'binaries/cairnbin-cli-linux-arm64'
                    }
                }
                stage('CLI Darwin AMD64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            timeout -k 30 3600 docker run --rm --no-healthcheck --memory=8g --cpus=2 --cpu-shares=256 \
                                --name "${PROJECT_NAME}-$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)" \
                                -v ${WORKSPACE}:/app \
                                -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -e PROJECT_TMP_DIR=${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=darwin \
                                -e GOARCH=amd64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINBUILD_DIR}/${PROJECT_NAME}-cli-darwin-amd64 ./src/client
                                mkdir -p binaries && cp "${BINBUILD_DIR}/cairnbin-cli-darwin-amd64" binaries/
                        '''
                        stash name: 'cli-darwin-amd64', includes: 'binaries/cairnbin-cli-darwin-amd64'
                    }
                }
                stage('CLI Darwin ARM64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            timeout -k 30 3600 docker run --rm --no-healthcheck --memory=8g --cpus=2 --cpu-shares=256 \
                                --name "${PROJECT_NAME}-$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)" \
                                -v ${WORKSPACE}:/app \
                                -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -e PROJECT_TMP_DIR=${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=darwin \
                                -e GOARCH=arm64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINBUILD_DIR}/${PROJECT_NAME}-cli-darwin-arm64 ./src/client
                                mkdir -p binaries && cp "${BINBUILD_DIR}/cairnbin-cli-darwin-arm64" binaries/
                        '''
                        stash name: 'cli-darwin-arm64', includes: 'binaries/cairnbin-cli-darwin-arm64'
                    }
                }
                stage('CLI Windows AMD64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            timeout -k 30 3600 docker run --rm --no-healthcheck --memory=8g --cpus=2 --cpu-shares=256 \
                                --name "${PROJECT_NAME}-$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)" \
                                -v ${WORKSPACE}:/app \
                                -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -e PROJECT_TMP_DIR=${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=windows \
                                -e GOARCH=amd64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINBUILD_DIR}/${PROJECT_NAME}-cli-windows-amd64.exe ./src/client
                                mkdir -p binaries && cp "${BINBUILD_DIR}/cairnbin-cli-windows-amd64.exe" binaries/
                        '''
                        stash name: 'cli-windows-amd64.exe', includes: 'binaries/cairnbin-cli-windows-amd64.exe'
                    }
                }
                stage('CLI Windows ARM64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            timeout -k 30 3600 docker run --rm --no-healthcheck --memory=8g --cpus=2 --cpu-shares=256 \
                                --name "${PROJECT_NAME}-$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)" \
                                -v ${WORKSPACE}:/app \
                                -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -e PROJECT_TMP_DIR=${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=windows \
                                -e GOARCH=arm64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINBUILD_DIR}/${PROJECT_NAME}-cli-windows-arm64.exe ./src/client
                                mkdir -p binaries && cp "${BINBUILD_DIR}/cairnbin-cli-windows-arm64.exe" binaries/
                        '''
                        stash name: 'cli-windows-arm64.exe', includes: 'binaries/cairnbin-cli-windows-arm64.exe'
                    }
                }
                stage('CLI FreeBSD AMD64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            timeout -k 30 3600 docker run --rm --no-healthcheck --memory=8g --cpus=2 --cpu-shares=256 \
                                --name "${PROJECT_NAME}-$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)" \
                                -v ${WORKSPACE}:/app \
                                -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -e PROJECT_TMP_DIR=${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=freebsd \
                                -e GOARCH=amd64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINBUILD_DIR}/${PROJECT_NAME}-cli-freebsd-amd64 ./src/client
                                mkdir -p binaries && cp "${BINBUILD_DIR}/cairnbin-cli-freebsd-amd64" binaries/
                        '''
                        stash name: 'cli-freebsd-amd64', includes: 'binaries/cairnbin-cli-freebsd-amd64'
                    }
                }
                stage('CLI FreeBSD ARM64') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            timeout -k 30 3600 docker run --rm --no-healthcheck --memory=8g --cpus=2 --cpu-shares=256 \
                                --name "${PROJECT_NAME}-$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)" \
                                -v ${WORKSPACE}:/app \
                                -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -e PROJECT_TMP_DIR=${PROJECT_TMP_DIR} \
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                                -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                                -w /app \
                                -e CGO_ENABLED=0 \
                                -e GOOS=freebsd \
                                -e GOARCH=arm64 \
                                casjaysdev/go:latest \
                                go build -buildvcs=false -trimpath -ldflags "${LDFLAGS}" -o ${BINBUILD_DIR}/${PROJECT_NAME}-cli-freebsd-arm64 ./src/client
                                mkdir -p binaries && cp "${BINBUILD_DIR}/cairnbin-cli-freebsd-arm64" binaries/
                        '''
                        stash name: 'cli-freebsd-arm64', includes: 'binaries/cairnbin-cli-freebsd-arm64'
                    }
                }
            }
        }

        stage('Test') {
            agent { label 'amd64' }
            steps {
                sh '''
                    timeout -k 30 3600 docker run --rm --no-healthcheck --memory=8g --cpus=2 --cpu-shares=256 \
                        --name "${PROJECT_NAME}-$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)" \
                        -v ${WORKSPACE}:/app \
                                -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -e PROJECT_TMP_DIR=${PROJECT_TMP_DIR} \
                        -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                        -v ${GO_BUILD}:/usr/local/share/go/cache \
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                                -e GOCACHE=/usr/local/share/go/cache \
                        -w /app \
                        casjaysdev/go:latest \
                        go test -p 1 -v -cover ./...
                '''
            }
        }

        stage('Security') {
            parallel {
                stage('Secret scan') {
                    agent { label 'amd64' }
                    steps {
                        script {
                            def timerBuild = !currentBuild.getBuildCauses('hudson.triggers.TimerTrigger$TimerTriggerCause').isEmpty()
                            def scanArgs = timerBuild
                                ? 'git file://. --results=verified --exclude-paths=.github/trufflehog-exclude.txt --fail'
                                : 'git file://. --since-commit HEAD~1 --results=verified,unknown --exclude-paths=.github/trufflehog-exclude.txt --fail'
                            sh "timeout -k 30 3600 docker run --rm --no-healthcheck --memory=8g --cpus=2 --cpu-shares=256 --name ${PROJECT_NAME}-$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8) -v ${WORKSPACE}:/repo -w /repo trufflesecurity/trufflehog@sha256:9c7a8325d43a4af2960d3f21d61a08981d8a1bf0542e007efa2e47097e386452 ${scanArgs}"
                        }
                    }
                }
                stage('Workflow policy') {
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            bad=$(grep -RnE '^[[:space:]]*uses:' .github/ .gitea/ .forgejo/ 2>/dev/null | grep -vE '@[0-9a-f]{40}([[:space:]]|$)' || true)
                            if [ -n "$bad" ]; then echo "Unpinned workflow actions found:"; echo "$bad"; exit 1; fi
                            bad=$(grep -nE 'docker run.*(trufflesecurity/trufflehog|aquasec/trivy|release-cli)' Jenkinsfile | grep -v 'grep -nE' | grep -vE '@sha256:[0-9a-f]{64}' || true)
                            if [ -n "$bad" ]; then echo "Unpinned Jenkins images found:"; echo "$bad"; exit 1; fi
                        '''
                    }
                }
                stage('Vulnerability scan') {
                    when { expression { fileExists('go.sum') } }
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            timeout -k 30 3600 docker run --rm --no-healthcheck --memory=8g --cpus=2 --cpu-shares=256 \\
                                --name "${PROJECT_NAME}-$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)" \
                                -v ${WORKSPACE}:/app \\
                                -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \\
                                -v ${GO_BUILD}:/usr/local/share/go/cache \\
                                -e GOMODCACHE=/usr/local/share/go/pkg/mod \\
                                -e GOCACHE=/usr/local/share/go/cache \\
                                -w /app \\
                                casjaysdev/go:latest govulncheck ./...
                        '''
                    }
                }
                stage('Image scan') {
                    when { expression { fileExists('docker/Dockerfile') } }
                    agent { label 'amd64' }
                    steps {
                        sh '''
                            timeout -k 30 3600 docker build -t local/scan-target:ci -f docker/Dockerfile .
                            timeout -k 30 3600 docker run --rm --no-healthcheck --memory=8g --cpus=2 --cpu-shares=256 --name "${PROJECT_NAME}-$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)" -v /var/run/docker.sock:/var/run/docker.sock aquasec/trivy@sha256:6c905f47039ccead7e05e9c452b9a880e02d5a410d7eb6b70fa71fd9f7f54a36 image --exit-code 1 --severity CRITICAL,HIGH local/scan-target:ci
                        '''
                    }
                    post {
                        always {
                            sh 'docker rmi local/scan-target:ci || true'
                        }
                    }
                }
            }
        }

        // Stable Release - matches release.yml (tag push only)
        stage('Release: Stable') {
            agent { label 'amd64' }
            when {
                expression { env.BUILD_TYPE == 'release' }
            }
            steps {
                script {
                    def platforms = ['linux-amd64', 'linux-arm64', 'darwin-amd64', 'darwin-arm64', 'windows-amd64.exe', 'windows-arm64.exe', 'freebsd-amd64', 'freebsd-arm64']
                    platforms.each { unstash "server-${it}" }
                    if (env.HAS_CLI == 'true') {
                        platforms.each { unstash "cli-${it}" }
                    }
                }
                sh '''
                    echo "${VERSION}" > ${RELDIR}/version.txt

                    tar --exclude='.git' --exclude='.github' --exclude='.gitea' \
                        --exclude='.forgejo' --exclude='binaries' --exclude='releases' \
                        --exclude='*.tar.gz' \
                        -czf ${RELDIR}/${PROJECT_NAME}-${VERSION}-source.tar.gz .
                '''
                // SBOM tooling lives in the build image - never install it on the agent
                sh '''
                    timeout -k 30 3600 docker run --rm --no-healthcheck --memory=8g --cpus=2 --cpu-shares=256 \
                        --name "${PROJECT_NAME}-$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)" \
                        -v ${WORKSPACE}:/app \
                                -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -e PROJECT_TMP_DIR=${PROJECT_TMP_DIR} \
                        -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                        -v ${GO_BUILD}:/usr/local/share/go/cache \
                        -w /app \
                        -e GOFLAGS=-buildvcs=false \
                        -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                        -e GOCACHE=/usr/local/share/go/cache \
                        casjaysdev/go:latest \
                        cyclonedx-gomod mod -json -output "${RELDIR}/${PROJECT_NAME}-${VERSION}-sbom.cdx.json"
                '''
                sh '''
                    cd ${RELDIR}
                    FILES="$(ls)"
                    sha256sum $FILES > sha256.txt
                    sha512sum $FILES > sha512.txt
                '''
                archiveArtifacts artifacts: 'binaries/*', fingerprint: true
            }
        }

        // Beta Release - matches beta.yml (beta tag only)
        stage('Release: Beta') {
            agent { label 'amd64' }
            when {
                expression { env.BUILD_TYPE == 'beta' }
            }
            steps {
                script {
                    def platforms = ['linux-amd64', 'linux-arm64', 'darwin-amd64', 'darwin-arm64', 'windows-amd64.exe', 'windows-arm64.exe', 'freebsd-amd64', 'freebsd-arm64']
                    platforms.each { unstash "server-${it}" }
                    if (env.HAS_CLI == 'true') {
                        platforms.each { unstash "cli-${it}" }
                    }
                }
                sh '''
                    echo "${VERSION}" > ${RELDIR}/version.txt

                    tar --exclude='.git' --exclude='.github' --exclude='.gitea' \
                        --exclude='.forgejo' --exclude='binaries' --exclude='releases' \
                        --exclude='*.tar.gz' \
                        -czf ${RELDIR}/${PROJECT_NAME}-${VERSION}-source.tar.gz .
                '''
                // SBOM tooling lives in the build image - never install it on the agent
                sh '''
                    timeout -k 30 3600 docker run --rm --no-healthcheck --memory=8g --cpus=2 --cpu-shares=256 \
                        --name "${PROJECT_NAME}-$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)" \
                        -v ${WORKSPACE}:/app \
                                -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -e PROJECT_TMP_DIR=${PROJECT_TMP_DIR} \
                        -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                        -v ${GO_BUILD}:/usr/local/share/go/cache \
                        -w /app \
                        -e GOFLAGS=-buildvcs=false \
                        -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                        -e GOCACHE=/usr/local/share/go/cache \
                        casjaysdev/go:latest \
                        cyclonedx-gomod mod -json -output "${RELDIR}/${PROJECT_NAME}-${VERSION}-sbom.cdx.json"
                '''
                sh '''
                    cd ${RELDIR}
                    FILES="$(ls)"
                    sha256sum $FILES > sha256.txt
                    sha512sum $FILES > sha512.txt
                '''
                archiveArtifacts artifacts: 'binaries/*', fingerprint: true
            }
        }

        // Devel Release - matches devel.yml (main/master + scheduled)
        stage('Release: Devel') {
            agent { label 'amd64' }
            when {
                expression { env.BUILD_TYPE == 'devel' }
            }
            steps {
                script {
                    def platforms = ['linux-amd64', 'linux-arm64', 'darwin-amd64', 'darwin-arm64', 'windows-amd64.exe', 'windows-arm64.exe', 'freebsd-amd64', 'freebsd-arm64']
                    platforms.each { unstash "server-${it}" }
                    if (env.HAS_CLI == 'true') {
                        platforms.each { unstash "cli-${it}" }
                    }
                }
                sh '''
                    echo "${VERSION}" > ${RELDIR}/version.txt

                    tar --exclude='.git' --exclude='.github' --exclude='.gitea' \
                        --exclude='.forgejo' --exclude='binaries' --exclude='releases' \
                        --exclude='*.tar.gz' \
                        -czf ${RELDIR}/${PROJECT_NAME}-${VERSION}-source.tar.gz .
                '''
                // SBOM tooling lives in the build image - never install it on the agent
                sh '''
                    timeout -k 30 3600 docker run --rm --no-healthcheck --memory=8g --cpus=2 --cpu-shares=256 \
                        --name "${PROJECT_NAME}-$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)" \
                        -v ${WORKSPACE}:/app \
                                -v ${PROJECT_TMP_DIR}:${PROJECT_TMP_DIR} \
                                -e PROJECT_TMP_DIR=${PROJECT_TMP_DIR} \
                        -v ${GO_CACHE}:/usr/local/share/go/pkg/mod \
                        -v ${GO_BUILD}:/usr/local/share/go/cache \
                        -w /app \
                        -e GOFLAGS=-buildvcs=false \
                        -e GOMODCACHE=/usr/local/share/go/pkg/mod \
                        -e GOCACHE=/usr/local/share/go/cache \
                        casjaysdev/go:latest \
                        cyclonedx-gomod mod -json -output "${RELDIR}/${PROJECT_NAME}-${VERSION}-sbom.cdx.json"
                '''
                sh '''
                    cd ${RELDIR}
                    FILES="$(ls)"
                    sha256sum $FILES > sha256.txt
                    sha512sum $FILES > sha512.txt
                '''
                archiveArtifacts artifacts: 'binaries/*', fingerprint: true
            }
        }

        // Docker - matches docker.yml (ALL branches and tags)
        stage('Docker') {
            agent { label 'amd64' }
            steps {
                script {
                    def tags = "-t ${REGISTRY}:${COMMIT_ID}"

                    if (env.BUILD_TYPE == 'release') {
                        // Release tag - version, latest, YYMM
                        def yymm = new Date().format('yyMM')
                        tags += " -t ${REGISTRY}:${VERSION}"
                        tags += " -t ${REGISTRY}:latest"
                        tags += " -t ${REGISTRY}:${yymm}"
                    } else if (env.BUILD_TYPE == 'beta') {
                        // Beta tag - beta
                        tags += " -t ${REGISTRY}:beta"
                    }
                    // else: all other branches get only the {commit_id} tag
                    // above — :devel is built separately by the "Docker: Devel"
                    // stage below, never by this stage

                    // Login to container registry
                    // Works with: ghcr.io, registry.gitlab.com, gitea/forgejo, docker.io
                    sh """
                        echo "\${GIT_TOKEN}" | docker login ${REGISTRY.split('/')[0]} -u ${PROJECT_ORG} --password-stdin
                    """

                    // Build multi-arch with OCI labels and manifest annotations
                    sh """
                        timeout -k 5 60 docker buildx create --name multiarch-builder --use 2>/dev/null || timeout -k 5 60 docker buildx use multiarch-builder
                        timeout -k 30 3600 docker buildx build \
                            -f docker/Dockerfile \
                            --platform linux/amd64,linux/arm64 \
                            --build-arg VERSION="${VERSION}" \
                            --build-arg COMMIT_ID="${COMMIT_ID}" \
                            --build-arg BUILD_DATE="${BUILD_DATE}" \
                            --build-arg BUILD_EPOCH="${BUILD_EPOCH}" \
                            --label "org.opencontainers.image.vendor=${PROJECT_ORG}" \
                            --label "org.opencontainers.image.authors=${PROJECT_ORG}" \
                            --label "org.opencontainers.image.title=${PROJECT_NAME}" \
                            --label "org.opencontainers.image.base.name=${PROJECT_NAME}" \
                            --label "org.opencontainers.image.description=${PROJECT_NAME} - standard image (alpine)" \
                            --label "org.opencontainers.image.licenses=GPL-3.0-or-later" \
                            --label "org.opencontainers.image.version=${VERSION}" \
                            --label "org.opencontainers.image.created=${BUILD_DATE}" \
                            --label "org.opencontainers.image.revision=${COMMIT_ID}" \
                            --label "org.opencontainers.image.url=https://${GIT_FQDN}/${PROJECT_ORG}/${INTERNAL_NAME}" \
                            --label "org.opencontainers.image.source=https://${GIT_FQDN}/${PROJECT_ORG}/${INTERNAL_NAME}" \
                            --label "org.opencontainers.image.documentation=${DOCS_URL}" \
                            --annotation "manifest:org.opencontainers.image.vendor=${PROJECT_ORG}" \
                            --annotation "manifest:org.opencontainers.image.authors=${PROJECT_ORG}" \
                            --annotation "manifest:org.opencontainers.image.title=${PROJECT_NAME}" \
                            --annotation "manifest:org.opencontainers.image.base.name=${PROJECT_NAME}" \
                            --annotation "manifest:org.opencontainers.image.description=${PROJECT_NAME} - standard image (alpine)" \
                            --annotation "manifest:org.opencontainers.image.licenses=GPL-3.0-or-later" \
                            --annotation "manifest:org.opencontainers.image.version=${VERSION}" \
                            --annotation "manifest:org.opencontainers.image.created=${BUILD_DATE}" \
                            --annotation "manifest:org.opencontainers.image.revision=${COMMIT_ID}" \
                            --annotation "manifest:org.opencontainers.image.url=https://${GIT_FQDN}/${PROJECT_ORG}/${INTERNAL_NAME}" \
                            --annotation "manifest:org.opencontainers.image.source=https://${GIT_FQDN}/${PROJECT_ORG}/${INTERNAL_NAME}" \
                            --annotation "manifest:org.opencontainers.image.documentation=${DOCS_URL}" \
                            ${tags} \
                            --push \
                            .
                    """
                    sh "timeout -k 5 300 docker pull ${REGISTRY}:${COMMIT_ID}"
                    sh "timeout -k 5 300 sh tests/image_check.sh ${REGISTRY}:${COMMIT_ID}"
                }
            }
        }

        // Docker Devel - matches docker.yml build-devel job (main/master push + daily cron, never the main Docker stage)
        stage('Docker: Devel') {
            agent { label 'amd64' }
            when {
                anyOf { branch 'main'; branch 'master' }
            }
            steps {
                script {
                    // Runs on every push to main/master (this pipeline's global cron trigger above
                    // also schedules this stage) and always builds Dockerfile.dev with a
                    // single static :devel tag - MODE=devel is baked into
                    // Dockerfile.dev via ENV, no extra build-arg needed here.
                    sh """
                        echo "\${GIT_TOKEN}" | docker login ${REGISTRY.split('/')[0]} -u ${PROJECT_ORG} --password-stdin
                    """

                    sh """
                        timeout -k 5 60 docker buildx create --name multiarch-builder --use 2>/dev/null || timeout -k 5 60 docker buildx use multiarch-builder
                        timeout -k 30 3600 docker buildx build \
                            -f docker/Dockerfile.dev \
                            --platform linux/amd64,linux/arm64 \
                            --build-arg COMMIT_ID="${COMMIT_ID}" \
                            --build-arg BUILD_DATE="${BUILD_DATE}" \
                            --build-arg BUILD_EPOCH="${BUILD_EPOCH}" \
                            --label "org.opencontainers.image.vendor=${PROJECT_ORG}" \
                            --label "org.opencontainers.image.authors=${PROJECT_ORG}" \
                            --label "org.opencontainers.image.title=${PROJECT_NAME}" \
                            --label "org.opencontainers.image.base.name=${PROJECT_NAME}" \
                            --label "org.opencontainers.image.description=${PROJECT_NAME} - development image (alpine, debug mode)" \
                            --label "org.opencontainers.image.licenses=GPL-3.0-or-later" \
                            --label "org.opencontainers.image.created=${BUILD_DATE}" \
                            --label "org.opencontainers.image.revision=${COMMIT_ID}" \
                            --label "org.opencontainers.image.url=https://${GIT_FQDN}/${PROJECT_ORG}/${INTERNAL_NAME}" \
                            --label "org.opencontainers.image.source=https://${GIT_FQDN}/${PROJECT_ORG}/${INTERNAL_NAME}" \
                            --label "org.opencontainers.image.documentation=${DOCS_URL}" \
                            --annotation "manifest:org.opencontainers.image.vendor=${PROJECT_ORG}" \
                            --annotation "manifest:org.opencontainers.image.authors=${PROJECT_ORG}" \
                            --annotation "manifest:org.opencontainers.image.title=${PROJECT_NAME}" \
                            --annotation "manifest:org.opencontainers.image.base.name=${PROJECT_NAME}" \
                            --annotation "manifest:org.opencontainers.image.description=${PROJECT_NAME} - development image (alpine, debug mode)" \
                            --annotation "manifest:org.opencontainers.image.licenses=GPL-3.0-or-later" \
                            --annotation "manifest:org.opencontainers.image.created=${BUILD_DATE}" \
                            --annotation "manifest:org.opencontainers.image.revision=${COMMIT_ID}" \
                            --annotation "manifest:org.opencontainers.image.url=https://${GIT_FQDN}/${PROJECT_ORG}/${INTERNAL_NAME}" \
                            --annotation "manifest:org.opencontainers.image.source=https://${GIT_FQDN}/${PROJECT_ORG}/${INTERNAL_NAME}" \
                            --annotation "manifest:org.opencontainers.image.documentation=${DOCS_URL}" \
                            -t ${REGISTRY}:devel \
                            --push \
                            .
                    """
                    sh "timeout -k 5 300 docker pull ${REGISTRY}:devel"
                    sh "timeout -k 5 300 sh tests/image_check.sh ${REGISTRY}:devel"
                }
            }
        }

    }

    post {
        always {
            cleanWs()
        }
    }
}
