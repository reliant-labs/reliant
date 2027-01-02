Pod::Spec.new do |s|
  s.name = 'ReliantScrollEdge'
  s.version = '1.0.0'
  s.summary = 'The system blur under controls that float over a scroll view.'
  s.license = { type: 'Proprietary' }
  s.author = 'Reliant Labs'
  s.homepage = 'https://reliantlabs.io'
  s.platforms = { ios: '16.4' }
  s.swift_version = '6.0'
  s.source = { path: '.' }
  s.static_framework = true
  s.dependency 'ExpoModulesCore'
  s.source_files = '**/*.swift'
end
